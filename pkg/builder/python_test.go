package builder

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/internal/container"
)

const flaskApp = "from flask import Flask\napp = Flask(__name__)\n"

func TestDetectPython(t *testing.T) {
	tests := []struct {
		name          string
		files         map[string]string
		source, entry string // the install step's source
		steps         int
	}{
		{"requirements", map[string]string{"requirements.txt": "flask", "main.py": flaskApp}, "requirements.txt", "main:app", 2},
		{"uv.lock wins", map[string]string{"uv.lock": "", "pyproject.toml": "[project]\ndependencies = [\"flask\"]\n", "requirements.txt": "x", "app.py": flaskApp}, "uv.lock", "app:app", 2},
		{"pyproject only", map[string]string{"pyproject.toml": "[project]\nrequires-python = \">=3.12\"\ndependencies = [\"flask\"]\n", "api.py": "app: Flask = make()\n"}, "pyproject.toml", "api:app", 2},
		{"requirements beside Poetry", map[string]string{"requirements.txt": "x", "poetry.lock": "", "wsgi.py": "application = get()\n"}, "requirements.txt", "wsgi:application", 2},
		{"django", map[string]string{"requirements.txt": "django", "manage.py": "", "shop/wsgi.py": "application = x()\n", "app.py": "app = 1\n",
			"app2it.toml": "[build]\ncommand = \"python manage.py collectstatic --noinput\"\n"}, "requirements.txt", "shop.wsgi:application", 3},
		{"configured entry", map[string]string{"requirements.txt": "x", "app2it.toml": "[run]\nentry = \"api.main:create\"\n"}, "requirements.txt", "api.main:create", 2},
		{"configured type", map[string]string{"package.json": "{}", "requirements.txt": "x", "main.py": flaskApp, "app2it.toml": "[run]\ntype = \"python\"\n"}, "requirements.txt", "main:app", 2},
		{"no dependencies", map[string]string{"main.py": "app = 1\n", "app2it.toml": "[run]\ntype = \"python\"\n"}, "none", "main:app", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := Detect(writeTree(t, tt.files))
			if err != nil {
				t.Fatal(err)
			}
			install := plan.Steps[0].Cmd
			if plan.Runtime != "python" || plan.LambdaRuntime != "python3.15" || plan.Entry != tt.entry ||
				install[len(install)-1] != tt.source || len(plan.Steps) != tt.steps {
				t.Fatalf("plan = %s %s entry %s source %s, %d steps", plan.Runtime, plan.LambdaRuntime, plan.Entry, install[len(install)-1], len(plan.Steps))
			}
			for _, s := range plan.Steps {
				if strings.Contains(s.String(), "import ") {
					t.Errorf("the log would show the script for %s", s.Name)
				}
			}
		})
	}
}

func TestDetectPythonRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		want  string
	}{
		"Poetry":           {map[string]string{"pyproject.toml": "[tool.poetry.dependencies]\nflask = \"*\"\n", "main.py": flaskApp}, "poetry export"},
		"Pipenv":           {map[string]string{"Pipfile": "", "main.py": flaskApp}, "pipenv requirements"},
		"older Python":     {map[string]string{"pyproject.toml": "[project]\nrequires-python = \">=3.12,<3.15\"\n", "main.py": flaskApp}, "runs Python 3.15"},
		"no entry":         {map[string]string{"requirements.txt": "x", "main.py": "def create_app():\n    app = Flask()\n"}, "create_app"},
		"entry is a file":  {map[string]string{"requirements.txt": "x", "app2it.toml": "[run]\nentry = \"main.py\"\n"}, "main:app"},
		"node with Python": {map[string]string{"app2it.toml": "[run]\ntype = \"python\"\nnode = \"24\"\n"}, "[run] node"},
	} {
		if _, err := Detect(writeTree(t, tt.files)); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tt.want)
		}
	}
}

// Projects that deployed before Python was supported keep their type.
func TestPythonFilesDontChangeExistingProjects(t *testing.T) {
	node, err := Detect(writeTree(t, map[string]string{"package.json": "{}", "server.js": "", "requirements.txt": "x", "main.py": flaskApp}))
	if err != nil || node.Runtime != "nodejs" {
		t.Fatalf("node project = %+v, %v", node, err)
	}
	site, err := Detect(writeTree(t, map[string]string{"index.html": "x", "requirements.txt": "x", "main.py": flaskApp}))
	if err != nil || site.Runtime != "static" {
		t.Fatalf("static site = %+v, %v", site, err)
	}
}

func TestPythonEntryDoesNotFollowLinksOut(t *testing.T) {
	outside := writeTree(t, map[string]string{"main.py": flaskApp})
	dir := writeTree(t, map[string]string{"requirements.txt": "x"})
	if err := os.Symlink(filepath.Join(outside, "main.py"), filepath.Join(dir, "main.py")); err != nil {
		t.Fatal(err)
	}
	if plan, err := Detect(dir); err == nil {
		t.Fatalf("read a file outside the project: %+v", plan)
	}
}

func TestAllowsPython(t *testing.T) {
	for spec, want := range map[string]bool{
		"": true, ">=3.9": true, ">=3.15": true, ">=3.15.2": true, "~=3.12": true, "==3.*": true, ">=3.10,<4": true, "==3.15.*": true, "<=3.15": true, "!=3.14.*": true, "nonsense": true,
		"<3.15": false, ">=3.16": false, "==3.12.*": false, "~=3.12.0": false, "==3.14": false, ">=3.9, <3.13": false, "!=3.15.*": false,
	} {
		if got := allowsPython(spec); got != want {
			t.Errorf("allowsPython(%q) = %v", spec, got)
		}
	}
}

func TestCheckPythonEntry(t *testing.T) {
	dir := writeTree(t, map[string]string{"main.py": "", "api/__init__.py": "", "api/web.py": ""})
	for _, ok := range []string{"main:app", "api:app", "api.web:app", "asgi:api.web:app"} {
		if err := CheckEntry(dir, &Plan{Runtime: "python", Entry: ok}); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	if err := CheckEntry(dir, &Plan{Runtime: "python", Entry: "api.gone:app"}); err == nil {
		t.Error("accepted a missing module")
	}
}

// TestPythonBuildScript covers the parts that need no network, on this
// machine's Python.
func TestPythonBuildScript(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	script := func(dir string, args ...string) (string, error) {
		cmd := exec.Command(python, append([]string{"-I", "-c", pythonBuild}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	dir := writeTree(t, map[string]string{
		"json.py": "raise SystemExit('shadowed')", "main.py": "import dep\napp = dep.x\n", "tests/test_app.py": "mine", ".venv/pyvenv.cfg": "", ".venv/lib/big.py": "",
		".app2it/python/dep/__init__.py": "x = 1\n", ".app2it/python/bin/tool": "", ".app2it/python/tests/theirs.py": "", ".app2it/python/one.py": "",
	})
	if out, err := script(dir, "build", "python3 -c 'import dep; open(\"built\", \"w\").write(str(dep.x))'"); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	if out, err := script(dir, "package"); err != nil {
		t.Fatalf("package: %v\n%s", err, out)
	}
	for name, want := range map[string]bool{"built": true, "dep/__init__.py": true, "one.py": true, "tests/test_app.py": true,
		"tests/theirs.py": false, "bin/tool": false, ".venv/pyvenv.cfg": false, ".app2it/python/dep/__init__.py": false} {
		if exists(dir, name) != want {
			t.Errorf("%s exists = %v, want %v", name, !want, want)
		}
	}
	compiled, _ := filepath.Glob(filepath.Join(dir, "dep", "__pycache__", "*.pyc"))
	if len(compiled) != 1 {
		t.Fatalf("compiled files = %v", compiled)
	}
	// Tracebacks name the path the release runs from; flags 1 = hash-based, unchecked.
	if b, _ := os.ReadFile(compiled[0]); !bytes.Contains(b, []byte("/var/task/dep/__init__.py")) || b[4] != 1 {
		t.Errorf("compiled file has the wrong path or mode: % x", b[:16])
	}

	clash := writeTree(t, map[string]string{"utils/__init__.py": "mine", ".app2it/python/utils/__init__.py": "theirs"})
	if out, err := script(clash, "package"); err == nil || !strings.Contains(out, "utils") {
		t.Fatalf("name clash: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(clash, "utils", "__init__.py")); string(b) != "mine" {
		t.Fatalf("the app's file is now %q", b)
	}
	if out, err := script(dir, "install", "2.0", "none"); err == nil || !strings.Contains(out, "not 2.0") {
		t.Fatalf("wrong Python version: %v\n%s", err, out)
	}
}

// TestPythonContainerBuild installs real packages in AWS's build image.
func TestPythonContainerBuild(t *testing.T) {
	rt := container.Detect()
	if rt == "" || testing.Short() {
		t.Skip("needs a container runtime")
	}
	const project = "[project]\nname = \"shop\"\nversion = \"0\"\nrequires-python = \">=3.12\"\ndependencies = [\"itsdangerous==2.2.0\"]\n"
	const app = "import itsdangerous\napp = lambda environ, start: None\n"
	const lock = `version = 1
requires-python = ">=3.12"

[[package]]
name = "itsdangerous"
version = "2.2.0"
source = { registry = "https://pypi.org/simple" }
wheels = [
    { url = "https://files.pythonhosted.org/packages/04/96/92447566d16df59b2a776c0fb82dbc4d9e07cd95062562af01e408583fc4/itsdangerous-2.2.0-py3-none-any.whl", hash = "sha256:c6242fc49e35958c8b15141343aa660db5fc54d4f13a1db01a3f5891b98700ef" },
]

[[package]]
name = "shop"
version = "0"
source = { virtual = "." }
dependencies = [{ name = "itsdangerous" }]
`
	for name, files := range map[string]map[string]string{
		"requirements": {"requirements.txt": "itsdangerous==2.2.0\n", "main.py": app},
		"uv.lock":      {"pyproject.toml": project, "uv.lock": lock, "main.py": app},
		// Only the named index has the package: the default one doesn't answer.
		"explicit index": {"pyproject.toml": project + `[[tool.uv.index]]
name = "acme"
url = "https://pypi.org/simple"
explicit = true
[[tool.uv.index]]
url = "http://127.0.0.1:1/simple"
default = true
[tool.uv.sources]
itsdangerous = { index = "acme" }
`, "uv.lock": lock, "main.py": app},
		"src layout": {"pyproject.toml": project + "[build-system]\nrequires = [\"hatchling\"]\nbuild-backend = \"hatchling.build\"\n",
			"src/shop/__init__.py": app, "app2it.toml": "[run]\nentry = \"shop:app\"\n[build]\ncommand = \"python3 -c 'import shop, itsdangerous'\"\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, files)
			plan, err := Detect(dir)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			defer cancel()
			var log bytes.Buffer
			if err := (&ContainerExecutor{Runtime: rt}).Run(ctx, BuildSpec{Dir: dir, Runtime: plan.LambdaRuntime, Steps: plan.Steps}, &log); err != nil {
				t.Fatalf("%v\n%s", err, log.String())
			}
			if err := CheckEntry(dir, plan); err != nil {
				t.Fatal(err)
			}
			compiled, _ := fs.Glob(os.DirFS(dir), "itsdangerous/__pycache__/*.cpython-315.pyc")
			if !exists(dir, "itsdangerous/__init__.py") || len(compiled) == 0 {
				t.Fatalf("package missing or not compiled\n%s", log.String())
			}
		})
	}
}
