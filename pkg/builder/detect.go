package builder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/app2it/app2it/pkg/models"
)

// ErrUnsupported is returned when no supported project type is detected.
var ErrUnsupported = errors.New("unsupported project")

// ManifestFile is the optional project configuration file.
const ManifestFile = "app2it.toml"

// retiredManifestFile is the manifest's name before the rename. A repository
// that still has it is refused with a message, rather than built without its
// settings.
const retiredManifestFile = "appit.toml"

// Step is one build command, run in the source directory.
type Step struct {
	Name string   `json:"name"`
	Cmd  []string `json:"cmd"`
	// Show replaces Cmd in the build log, for commands that carry a script.
	Show string `json:"show,omitempty"`
}

func (s Step) String() string {
	if s.Show != "" {
		return s.Show
	}
	return strings.Join(s.Cmd, " ")
}

// Plan describes how to build and run a project.
type Plan struct {
	Runtime string `json:"runtime"`
	// LambdaRuntime is the Web Functions runtime to build for and release on,
	// such as "nodejs24.x". Static sites and binaries run on Node too.
	LambdaRuntime  string `json:"lambda_runtime"`
	PackageManager string `json:"package_manager"` // npm, pnpm, yarn or uv
	Steps          []Step `json:"steps"`
	// Entry is the file, relative to the bundle root, that the Web Functions
	// runtime imports. It may be produced by the build, so it is checked
	// after the build with CheckEntry. For Python it is module:callable.
	Entry string `json:"entry"`
	// Static and Binary describe "static" and "binary" runtimes, served
	// by app2it's own entry file (RuntimeEntry).
	StaticDir string `json:"static_dir,omitempty"`
	SPA       bool   `json:"spa,omitempty"`
	Binary    string `json:"binary,omitempty"`
	// Jobs are the validated [[jobs]] entries.
	Jobs []models.Job `json:"jobs,omitempty"`
	// Tasks are the validated [[tasks]] entries.
	Tasks []models.Task `json:"tasks,omitempty"`
	// Database is true when app2it.toml enables a database ([database]
	// enabled = true); the pool provisions it on first build.
	Database bool `json:"database,omitempty"`
	// SharedPreviews is true when app2it.toml lets branch previews use the
	// production database ([database] preview = "shared").
	SharedPreviews bool `json:"shared_previews,omitempty"`
	// Secrets are the variables the build requires ([build] secrets).
	Secrets []string `json:"secrets,omitempty"`
	// Warnings are surfaced in the build log but do not fail the build.
	Warnings []string `json:"warnings,omitempty"`
}

type packageJSON struct {
	Main           string            `json:"main"`
	Scripts        map[string]string `json:"scripts"`
	PackageManager string            `json:"packageManager"`
	Engines        engines           `json:"engines"`
}

// engines is package.json's engines.node. Old packages use other shapes for
// engines, which npm ignores and so does this.
type engines struct{ Node string }

func (e *engines) UnmarshalJSON(b []byte) error {
	var m map[string]any
	if json.Unmarshal(b, &m) == nil {
		e.Node, _ = m["node"].(string)
	}
	return nil
}

// Detect inspects a source tree and returns its build plan: a Node.js or
// Python app, a static site or a binary, configured by the project's own
// files and an optional app2it.toml.
func Detect(dir string) (*Plan, error) {
	manifest, err := LoadManifest(dir)
	if err != nil {
		return nil, err
	}
	jobs, err := PlanJobs(manifest.Jobs)
	if err != nil {
		return nil, err
	}
	tasks, err := PlanTasks(manifest.Tasks, jobs)
	if err != nil {
		return nil, err
	}
	switch manifest.Database.Preview {
	case "", "separate", "shared":
	default:
		return nil, fmt.Errorf("app2it.toml: [database] preview is %q; use \"separate\" (the default) or \"shared\"", manifest.Database.Preview)
	}
	plan, err := detect(dir, manifest)
	if err != nil {
		return nil, err
	}
	plan.SharedPreviews = manifest.Database.Preview == "shared"
	if len(tasks) > 0 && plan.StaticDir != "" {
		return nil, errStaticTasks
	}
	plan.Jobs, plan.Tasks, plan.Secrets = jobs, tasks, manifest.Build.Secrets
	return plan, nil
}

func detect(dir string, manifest *models.App2itManifest) (*Plan, error) {
	kind, err := runtimeKind(dir, manifest)
	if err != nil {
		return nil, err
	}
	if kind == "python" {
		return detectPython(dir, manifest)
	}
	if kind != "nodejs" {
		return detectServed(dir, manifest, kind)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: no package.json found; app2it deploys Node.js apps, Python apps (a requirements.txt, pyproject.toml or uv.lock), static sites (an index.html, or [run] type = \"static\") and binaries ([run] type = \"binary\")", ErrUnsupported)
	}
	if err != nil {
		return nil, err
	}
	var pkg packageJSON
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return nil, fmt.Errorf("parse package.json: %w", err)
	}

	node, warnings, err := chooseNode(manifest, pkg.Engines.Node)
	if err != nil {
		return nil, err
	}
	plan := &Plan{Runtime: "nodejs", LambdaRuntime: lambdaRuntime(node), Database: manifest.Database.Enabled, Warnings: warnings}
	pm, err := detectPackageManager(dir, pkg, node)
	if err != nil {
		return nil, err
	}
	plan.PackageManager = pm.name
	plan.Warnings = append(plan.Warnings, pm.warnings...)

	plan.Steps = append(plan.Steps, Step{Name: "install", Cmd: pm.install})
	switch {
	case manifest.Build.Command != "":
		plan.Steps = append(plan.Steps, Step{Name: "build", Cmd: []string{"sh", "-c", manifest.Build.Command}})
	case pkg.Scripts["build"] != "":
		plan.Steps = append(plan.Steps, Step{Name: "build", Cmd: pm.runBuild})
	}
	if pm.prune != nil {
		plan.Steps = append(plan.Steps, Step{Name: "prune", Cmd: pm.prune})
	}

	entry, warnings, err := resolveEntry(dir, pkg, manifest)
	if err != nil {
		return nil, err
	}
	plan.Entry = entry
	plan.Warnings = append(plan.Warnings, warnings...)

	if !mentionsPort(dir) {
		plan.Warnings = append(plan.Warnings, "no reference to process.env.PORT found; the app must listen on the port in $PORT (3000 on Lambda Web Functions)")
	}
	return plan, nil
}

// LoadManifest reads app2it.toml from dir. A missing file yields an empty
// manifest; unknown keys are errors, so typos don't silently do nothing.
func LoadManifest(dir string) (*models.App2itManifest, error) {
	var m models.App2itManifest
	md, err := toml.DecodeFile(filepath.Join(dir, ManifestFile), &m)
	if errors.Is(err, fs.ErrNotExist) {
		if _, statErr := os.Stat(filepath.Join(dir, retiredManifestFile)); statErr == nil {
			return nil, fmt.Errorf("%s is no longer read: rename it to %s", retiredManifestFile, ManifestFile)
		}
		return &m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", ManifestFile, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("%s: unknown setting(s) %s", ManifestFile, strings.Join(keys, ", "))
	}
	return &m, nil
}

type packageManager struct {
	name     string
	install  []string
	runBuild []string
	prune    []string // nil when the manager has no portable prune
	warnings []string
}

var yarnNodeModulesLinker = regexp.MustCompile(`(?m)^\s*nodeLinker:\s*["']?node-modules["']?\s*$`)

// packageManagerName is the packageManager field, or the manager of whichever
// lockfile is present.
func packageManagerName(dir string, pkg packageJSON) string {
	name := strings.SplitN(pkg.PackageManager, "@", 2)[0]
	if name == "" {
		switch {
		case exists(dir, "package-lock.json") || exists(dir, "npm-shrinkwrap.json"):
			name = "npm"
		case exists(dir, "pnpm-lock.yaml"):
			name = "pnpm"
		case exists(dir, "yarn.lock"):
			name = "yarn"
		case exists(dir, "bun.lock") || exists(dir, "bun.lockb"):
			name = "bun"
		default:
			name = "npm"
		}
	}
	return name
}

// detectPackageManager picks npm, pnpm, or yarn from the packageManager
// field, falling back to whichever lockfile is present.
func detectPackageManager(dir string, pkg packageJSON, node string) (*packageManager, error) {
	viaCorepack := func(args ...string) []string { return append(corepack(node), args...) }
	name := packageManagerName(dir, pkg)
	switch name {
	case "npm":
		pm := &packageManager{name: "npm", runBuild: []string{"npm", "run", "build"}, prune: []string{"npm", "prune", "--omit=dev"}}
		if exists(dir, "package-lock.json") || exists(dir, "npm-shrinkwrap.json") {
			pm.install = []string{"npm", "ci"}
		} else {
			pm.install = []string{"npm", "install"}
			pm.warnings = append(pm.warnings, "no package-lock.json: dependency versions are not pinned; commit a lockfile for reproducible builds")
		}
		return pm, nil
	case "pnpm":
		return &packageManager{
			name:     "pnpm",
			install:  viaCorepack("pnpm", "install", "--frozen-lockfile"),
			runBuild: viaCorepack("pnpm", "run", "build"),
			prune:    viaCorepack("pnpm", "prune", "--prod"),
		}, nil
	case "yarn":
		pm := &packageManager{name: "yarn", runBuild: viaCorepack("yarn", "run", "build")}
		rc, err := os.ReadFile(filepath.Join(dir, ".yarnrc.yml"))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Yarn 1 (classic) always installs into node_modules.
			pm.install = viaCorepack("yarn", "install", "--frozen-lockfile")
		case err != nil:
			return nil, err
		case !yarnNodeModulesLinker.Match(rc):
			return nil, fmt.Errorf("%w: Yarn Plug'n'Play is not supported; add \"nodeLinker: node-modules\" to .yarnrc.yml", ErrUnsupported)
		default:
			pm.install = viaCorepack("yarn", "install", "--immutable")
		}
		pm.warnings = append(pm.warnings, "yarn has no portable prune: dev dependencies are included in the bundle")
		return pm, nil
	case "bun":
		return nil, fmt.Errorf("%w: bun is not supported; use npm, pnpm, or yarn", ErrUnsupported)
	default:
		return nil, fmt.Errorf("%w: unknown packageManager %q in package.json", ErrUnsupported, pkg.PackageManager)
	}
}

// resolveEntry finds the file the runtime imports: the
// manifest's run.entry, a "node <file>" start script, package.json main, or
// a conventional entry file.
func resolveEntry(dir string, pkg packageJSON, m *models.App2itManifest) (string, []string, error) {
	if m.Run.Entry != "" {
		entry, err := cleanEntry(m.Run.Entry)
		return entry, nil, err
	}

	var warnings []string
	if start := strings.TrimSpace(pkg.Scripts["start"]); start != "" {
		fields := strings.Fields(start)
		var files, flags []string
		for _, f := range fields[1:] {
			if strings.HasPrefix(f, "-") {
				flags = append(flags, f)
			} else {
				files = append(files, f)
			}
		}
		switch {
		case fields[0] != "node" || len(files) != 1 || strings.ContainsAny(start, "&|;$`<>"):
			return "", nil, fmt.Errorf("%w: the start script %q can't run on Lambda Web Functions, which import a file instead of running a command; set [run] entry in %s", ErrUnsupported, start, ManifestFile)
		case files[0] != ".":
			if len(flags) > 0 {
				warnings = append(warnings, fmt.Sprintf("node flags in the start script (%s) are not applied on Lambda Web Functions", strings.Join(flags, " ")))
			}
			entry, err := cleanEntry(files[0])
			return entry, warnings, err
		}
	}
	if pkg.Main != "" {
		entry, err := cleanEntry(pkg.Main)
		return entry, warnings, err
	}
	for _, candidate := range []string{"server.js", "index.js", "app.js"} {
		if exists(dir, candidate) {
			return candidate, warnings, nil
		}
	}
	return "", nil, fmt.Errorf("%w: no entry file found; add server.js or index.js, set \"main\" in package.json, or set [run] entry in %s", ErrUnsupported, ManifestFile)
}

func cleanEntry(p string) (string, error) {
	clean := path.Clean(filepath.ToSlash(p))
	if path.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w: entry %q must be a file inside the project", ErrUnsupported, p)
	}
	return clean, nil
}

// CheckEntry verifies, after the build, that the plan's entry file exists.
func CheckEntry(dir string, plan *Plan) error {
	if plan.Runtime == "python" {
		return checkPythonEntry(dir, plan.Entry)
	}
	if !exists(dir, filepath.FromSlash(plan.Entry)) {
		return fmt.Errorf("entry file %q does not exist after the build; check [run] entry in %s or your build output", plan.Entry, ManifestFile)
	}
	return nil
}

// exists reports whether name is a regular file inside dir. Symlinks are
// followed only within dir: after a build, dir holds untrusted output.
func exists(dir, name string) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Stat(name)
	return err == nil && info.Mode().IsRegular()
}

// maxPortScanBytes bounds how much source mentionsPort reads.
const maxPortScanBytes = 32 << 20

// mentionsPort reports whether any JavaScript or TypeScript source outside
// node_modules reads process.env.PORT. Frameworks that read PORT internally
// will produce a false warning, which is why this only warns.
func mentionsPort(dir string) bool {
	found := false
	var scanned int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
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
		b, err := os.ReadFile(p)
		if err == nil && (bytes.Contains(b, []byte("process.env.PORT")) || bytes.Contains(b, []byte(`process.env["PORT"]`))) {
			found = true
		}
		return nil
	})
	return found
}
