package builder

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Preflight is what can be said about an app's files without building it.
type Preflight struct {
	Plan     *Plan    // nil when the project type isn't supported
	Problems []string // each stops a deploy
	Warnings []string // each may be fine
	Files    []string // the files that decide how the app deploys, relative to its directory
}

// Inspect reads the app in dir and says what would stop it from deploying. It
// runs nothing. A clean result doesn't mean that the build passes or that the
// app starts.
func Inspect(dir string) Preflight {
	var p Preflight
	for _, name := range []string{ManifestFile, "package.json", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", ".yarnrc.yml",
		"pyproject.toml", "uv.lock", "requirements.txt"} {
		if exists(dir, name) {
			p.Files = append(p.Files, name)
		}
	}
	plan, err := Detect(dir)
	if err != nil {
		p.Problems = append(p.Problems, err.Error())
		return p
	}
	p.Plan, p.Warnings = plan, plan.Warnings
	p.checkLockfile(dir)
	p.checkEntry(dir)
	if plan.StaticDir != "" {
		return p
	}
	if names := webSocketPackages(dir, plan); len(names) > 0 {
		p.Warnings = append(p.Warnings, "it uses "+strings.Join(names, ", ")+": visitors can't open WebSocket connections to an app on app2it. Use polling or server-sent events")
	}
	if file := listensOnLoopback(dir); file != "" {
		p.Warnings = append(p.Warnings, file+" listens on localhost: the released app must listen on 0.0.0.0")
	}
	return p
}

// checkLockfile finds a missing lockfile that the install command insists on.
// Detect already warns about the npm and Python cases.
func (p *Preflight) checkLockfile(dir string) {
	pm := p.Plan.PackageManager
	if pm != "pnpm" && pm != "yarn" {
		return
	}
	packages, err := Packages(dir)
	if err != nil || packages.Missing == "" {
		return
	}
	if pm == "yarn" && !exists(dir, ".yarnrc.yml") {
		p.Warnings = append(p.Warnings, "no yarn.lock: dependency versions are not pinned; commit a lockfile for reproducible builds")
		return
	}
	file := map[string]string{"pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock"}[pm]
	p.Problems = append(p.Problems, "no "+file+": the build installs exactly what the lockfile says. Run "+pm+" install and commit "+file)
}

// installScript names a script of package.json that runs when packages are
// installed, and so may make files, or "".
func installScript(dir string, plan *Plan) string {
	if plan.Runtime == "python" || !slices.ContainsFunc(plan.Steps, func(s Step) bool { return s.Name == "install" }) {
		return ""
	}
	var pkg packageJSON
	if raw, err := readSource(dir, "package.json"); err != nil || json.Unmarshal(raw, &pkg) != nil {
		return ""
	}
	for _, name := range []string{"preinstall", "install", "postinstall", "prepare"} {
		if pkg.Scripts[name] != "" {
			return name
		}
	}
	return ""
}

// missing reports a path that the release needs. It may still be made by a
// script that runs on install.
func (p *Preflight) missing(dir, what string) {
	if script := installScript(dir, p.Plan); script != "" {
		p.Warnings = append(p.Warnings, what+" doesn't exist: a deploy fails unless the "+script+" script makes it")
		return
	}
	p.Problems = append(p.Problems, what+" doesn't exist, and there is no build step that could make it")
}

// checkEntry looks for the file the runtime loads, unless a build step may
// still make it.
func (p *Preflight) checkEntry(dir string) {
	if slices.ContainsFunc(p.Plan.Steps, func(s Step) bool { return s.Name == "build" }) {
		return
	}
	switch p.Plan.Runtime {
	case "nodejs":
		if !exists(dir, filepath.FromSlash(p.Plan.Entry)) {
			p.missing(dir, "the entry file "+p.Plan.Entry)
			return
		}
		p.Files = append(p.Files, p.Plan.Entry)
	case "python":
		if err := CheckEntry(dir, p.Plan); err != nil {
			p.Problems = append(p.Problems, err.Error())
		}
	case "static":
		if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p.Plan.StaticDir))); err != nil || !info.IsDir() {
			p.missing(dir, "[static] dir "+p.Plan.StaticDir)
		}
	case "binary":
		if !exists(dir, filepath.FromSlash(p.Plan.Binary)) {
			p.missing(dir, "the binary "+p.Plan.Binary)
			return
		}
		p.Files = append(p.Files, p.Plan.Binary)
	}
}

// Packages that serve WebSocket connections. Some, such as ws, are also
// clients, which work.
var (
	nodeWebSockets   = []string{"ws", "socket.io", "express-ws", "@fastify/websocket", "koa-websocket", "@nestjs/websockets", "uWebSockets.js"}
	pythonWebSockets = []string{"websockets", "python-socketio", "flask-socketio", "flask-sock", "channels", "streamlit"}
	requirementName  = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)`)
)

// webSocketPackages names the app's direct dependencies that serve WebSockets.
func webSocketPackages(dir string, plan *Plan) []string {
	uses := map[string]bool{}
	known := nodeWebSockets
	if plan.Runtime == "python" {
		known = pythonWebSockets
		add := func(line string) {
			if m := requirementName.FindStringSubmatch(line); m != nil {
				uses[strings.ReplaceAll(strings.ToLower(m[1]), "_", "-")] = true
			}
		}
		if raw, err := readSource(dir, "requirements.txt"); err == nil {
			for line := range strings.Lines(string(raw)) {
				add(line)
			}
		}
		var project pyproject
		if raw, err := readSource(dir, "pyproject.toml"); err == nil && toml.Unmarshal(raw, &project) == nil {
			for _, line := range project.Project.Dependencies {
				add(line)
			}
		}
	} else {
		var pkg struct {
			Dependencies map[string]any `json:"dependencies"`
		}
		if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil && json.Unmarshal(raw, &pkg) == nil {
			for name := range pkg.Dependencies {
				uses[name] = true
			}
		}
	}
	var found []string
	for _, name := range known {
		if uses[name] {
			found = append(found, name)
		}
	}
	return found
}

var loopbackListen = regexp.MustCompile(`\.listen\([^;\n]*["'](localhost|127\.0\.0\.1)["']`)

// listensOnLoopback names a source file that listens on this machine only.
func listensOnLoopback(dir string) string {
	found := ""
	scanSource(dir, func(name string, source []byte) bool {
		if loopbackListen.Match(source) {
			found = name
		}
		return found == ""
	})
	return found
}

// scanSource gives visit each JavaScript and TypeScript file outside
// node_modules, until it returns false.
func scanSource(dir string, visit func(name string, source []byte) bool) {
	var scanned int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipAll
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(p) {
		case ".js", ".mjs", ".cjs", ".ts", ".mts", ".cts":
		default:
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if scanned += info.Size(); scanned > maxPortScanBytes {
			return filepath.SkipAll
		}
		if source, err := os.ReadFile(p); err == nil {
			name, _ := filepath.Rel(dir, p)
			if !visit(filepath.ToSlash(name), source) {
				return filepath.SkipAll
			}
		}
		return nil
	})
}
