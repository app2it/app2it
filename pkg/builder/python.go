package builder

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/app2it/app2it/pkg/models"
)

// Python apps run on AWS's Python runtime, which loads an ASGI or WSGI
// callable and runs the HTTP server itself (docs/design/python-apps.md).

// PythonVersion is the only Python version Web Functions offer.
const PythonVersion = "3.15"

// PythonRuntime is its Web Functions runtime.
const PythonRuntime = "python" + PythonVersion

// previewRuntimes are runtimes AWS doesn't recommend for production yet. They
// need Pool.AllowPreviewRuntimes. Remove an entry when AWS makes it generally
// available.
var previewRuntimes = map[string]bool{PythonRuntime: true}

// IsPython reports whether a Web Functions runtime is a Python one.
func IsPython(runtime string) bool { return strings.HasPrefix(runtime, "python") }

//go:embed runtime/python-build.py
var pythonBuild string

// pythonStep runs one command of python-build.py. show is what the build log
// prints instead of the script.
func pythonStep(name, show string, args ...string) Step {
	return Step{Name: name, Show: show, Cmd: append([]string{"python3", "-I", "-c", pythonBuild}, args...)}
}

// isPython reports whether a project without a [run] type is a Python app.
// package.json and index.html win, so projects that deployed before Python
// was supported keep their type.
func isPython(dir string) bool {
	if exists(dir, "package.json") || exists(dir, "index.html") {
		return false
	}
	for _, name := range []string{"uv.lock", "requirements.txt", "pyproject.toml", "Pipfile"} {
		if exists(dir, name) {
			return true
		}
	}
	return false
}

type pyproject struct {
	Project struct {
		RequiresPython string   `toml:"requires-python"`
		Dependencies   []string `toml:"dependencies"`
		Dynamic        []string `toml:"dynamic"`
	} `toml:"project"`
	Tool struct {
		Poetry struct {
			Dependencies map[string]any `toml:"dependencies"`
		} `toml:"poetry"`
	} `toml:"tool"`
}

func detectPython(dir string, m *models.App2itManifest) (*Plan, error) {
	switch {
	case m.Run.Node != "":
		return nil, fmt.Errorf("[run] node does not apply to Python apps; remove it from %s", ManifestFile)
	case m.Run.Binary != "" || m.Static.Dir != "" || m.Static.SPA:
		return nil, fmt.Errorf("[run] binary and [static] do not apply to Python apps; remove them from %s", ManifestFile)
	}
	var project pyproject
	if exists(dir, "pyproject.toml") {
		if _, err := toml.DecodeFile(filepath.Join(dir, "pyproject.toml"), &project); err != nil {
			return nil, fmt.Errorf("parse pyproject.toml: %w", err)
		}
	}
	if want := project.Project.RequiresPython; !allowsPython(want) {
		return nil, fmt.Errorf("%w: pyproject.toml has requires-python = %q, and app2it runs Python %s", ErrUnsupported, want, PythonVersion)
	}
	plan := &Plan{Runtime: "python", LambdaRuntime: PythonRuntime, PackageManager: "uv", Database: m.Database.Enabled}
	source, err := pythonSource(dir, project)
	if err != nil {
		return nil, err
	}
	show := "uv pip install -r " + source
	switch source {
	case "uv.lock":
		show = "uv pip install (locked versions from uv.lock)"
	case "pyproject.toml":
		plan.Warnings = append(plan.Warnings, "no uv.lock: dependency versions are not pinned; run \"uv lock\" and commit uv.lock for reproducible builds")
	case "none":
		show = "no dependencies to install"
		plan.Warnings = append(plan.Warnings, "no dependencies found in requirements.txt or pyproject.toml")
	}
	plan.Steps = append(plan.Steps, pythonStep("install", show, "install", PythonVersion, source))
	if cmd := m.Build.Command; cmd != "" {
		plan.Steps = append(plan.Steps, pythonStep("build", cmd, "build", cmd))
	}
	plan.Steps = append(plan.Steps, pythonStep("package", "move packages next to the app and compile", "package"))
	if plan.Entry, err = pythonEntry(dir, m.Run.Entry); err != nil {
		return nil, err
	}
	return plan, nil
}

// pythonSource is the file to install dependencies from, or "none".
func pythonSource(dir string, project pyproject) (string, error) {
	const export = "%w: app2it can't install from %s; run %q and commit requirements.txt"
	switch {
	case exists(dir, "uv.lock") && exists(dir, "pyproject.toml"):
		return "uv.lock", nil
	case exists(dir, "requirements.txt"):
		return "requirements.txt", nil
	case exists(dir, "Pipfile"):
		return "", fmt.Errorf(export, ErrUnsupported, "Pipfile", "pipenv requirements > requirements.txt")
	case exists(dir, "poetry.lock") || len(project.Tool.Poetry.Dependencies) > 0:
		return "", fmt.Errorf(export, ErrUnsupported, "Poetry's files", "poetry export -o requirements.txt")
	}
	dynamic := false
	for _, field := range project.Project.Dynamic {
		dynamic = dynamic || field == "dependencies"
	}
	if len(project.Project.Dependencies) > 0 || dynamic {
		return "pyproject.toml", nil
	}
	return "none", nil
}

var (
	pythonName = `[A-Za-z_][A-Za-z0-9_]*`
	// AWS also accepts an "asgi:" or "wsgi:" prefix, when it guesses wrong.
	pythonEntryPoint = regexp.MustCompile(`^(?:(?:asgi|wsgi):)?(` + pythonName + `(?:\.` + pythonName + `)*):` + pythonName + `$`)
	pythonCallable   = regexp.MustCompile(`(?m)^(app|application)[ \t]*(?::[^=\n]+)?=[^=]`)
)

const pythonEntryHelp = "AWS runs the server and needs the app object, as module:name"

// pythonEntry is the entry point as module:callable. It reads the app's files
// as text and never runs them.
func pythonEntry(dir, configured string) (string, error) {
	if configured != "" {
		if !pythonEntryPoint.MatchString(configured) {
			return "", fmt.Errorf("[run] entry = %q in %s: %s, such as \"main:app\"", configured, ManifestFile, pythonEntryHelp)
		}
		return configured, nil
	}
	if exists(dir, "manage.py") {
		found, err := filepath.Glob(filepath.Join(dir, "*", "wsgi.py"))
		if err != nil {
			return "", err
		}
		var packages []string
		for _, f := range found {
			name := filepath.Base(filepath.Dir(f))
			if regexp.MustCompile("^"+pythonName+"$").MatchString(name) && exists(dir, name+"/wsgi.py") {
				packages = append(packages, name)
			}
		}
		if len(packages) == 1 {
			return packages[0] + ".wsgi:application", nil
		}
	}
	for _, module := range []string{"main", "app", "asgi", "wsgi", "api"} {
		source, err := readSource(dir, module+".py")
		if err != nil {
			return "", err
		}
		if match := pythonCallable.FindSubmatch(source); match != nil {
			return module + ":" + string(match[1]), nil
		}
	}
	return "", fmt.Errorf("%w: no Python entry point found. %s. Put \"app = ...\" at the top level of main.py, or set [run] entry = \"module:name\" in %s. "+
		"If a function creates your app, add a wsgi.py with \"from yourmodule import create_app\" and \"app = create_app()\"", ErrUnsupported, pythonEntryHelp, ManifestFile)
}

// readSource reads a file inside dir, without following a symlink out of it.
// A missing file is empty.
func readSource(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(name)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && (!info.Mode().IsRegular() || info.Size() > maxPortScanBytes)) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return root.ReadFile(name)
}

// checkPythonEntry verifies, after the build, that the entry module exists.
func checkPythonEntry(dir, entry string) error {
	match := pythonEntryPoint.FindStringSubmatch(entry)
	if match == nil {
		return fmt.Errorf("invalid Python entry point %q", entry)
	}
	file := strings.ReplaceAll(match[1], ".", "/")
	if !exists(dir, file+".py") && !exists(dir, file+"/__init__.py") {
		return fmt.Errorf("entry point %q: there is no %s.py after the build; check [run] entry in %s", entry, file, ManifestFile)
	}
	return nil
}

var pythonClause = regexp.MustCompile(`^(>=|<=|==|!=|~=|>|<)\s*(\d{1,9})(?:\.(\d{1,9}))?(?:\.(\d{1,9}))?(\.\*)?$`)

// allowsPython reports whether a requires-python specifier allows some release
// of PythonVersion. A specifier it can't read is allowed; uv has the last word.
func allowsPython(specifier string) bool {
	var major, minor int
	fmt.Sscanf(PythonVersion, "%d.%d", &major, &minor)
	from, to := version{major, minor}, version{major, minor + 1}
	for _, clause := range strings.Split(specifier, ",") {
		m := pythonClause.FindStringSubmatch(strings.TrimSpace(clause))
		if m == nil {
			continue
		}
		var v version
		parts := 0
		for _, p := range m[2:5] {
			if p == "" {
				break
			}
			fmt.Sscan(p, &v[parts])
			parts++
		}
		next := func(position int) version { // the first version after v's prefix
			n := version{}
			copy(n[:position+1], v[:position+1])
			n[position]++
			return n
		}
		low, high := version{}, maxVersion
		switch m[1] {
		case ">=":
			low = v
		case ">":
			low = v
			low[2]++ // Python releases have at most three parts
		case "<":
			high = v
		case "<=":
			high = v
			high[2]++
		case "==":
			low, high = v, v
			high[2]++
			if m[5] != "" {
				high = next(parts - 1)
			}
		case "~=":
			low, high = v, next(max(parts-2, 0))
		case "!=":
			if m[5] != "" && parts <= 2 && !(version{major, minor}).less(v) && (version{major, minor}).less(next(parts-1)) {
				return false
			}
		}
		if from.less(low) {
			from = low
		}
		if high.less(to) {
			to = high
		}
	}
	return from.less(to)
}
