package builder

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const needsLodash = `{"dependencies":{"lodash":"^4"}}`

func TestPackages(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		file    string
		content string
		missing string
		loose   []string
	}{
		{"static site", map[string]string{"index.html": "x"}, "", "", "", nil},
		{"node without packages", map[string]string{"package.json": `{"main":"a.js"}`}, "", "", "", nil},
		{"npm", map[string]string{"package.json": needsLodash, "package-lock.json": "L"}, "package-lock.json", "L", "", nil},
		{"npm prefers the shrinkwrap", map[string]string{"package.json": needsLodash, "package-lock.json": "L", "npm-shrinkwrap.json": "S"}, "npm-shrinkwrap.json", "S", "", nil},
		{"the manager's own lockfile", map[string]string{"package.json": `{"packageManager":"pnpm@10.0.0","dependencies":{"a":"1"}}`, "package-lock.json": "old", "pnpm-lock.yaml": "P"}, "pnpm-lock.yaml", "P", "", nil},
		{"yarn", map[string]string{"package.json": needsLodash, "yarn.lock": "Y"}, "yarn.lock", "Y", "", nil},
		{"static site with a build", map[string]string{"package.json": needsLodash, "package-lock.json": "L", "app2it.toml": "[static]\ndir = \"dist\"\n"}, "package-lock.json", "L", "", nil},
		{"no lockfile", map[string]string{"package.json": needsLodash}, "", "", "Run npm install, commit package-lock.json", nil},
		{"uv", map[string]string{"pyproject.toml": "[project]\nname=\"a\"\ndependencies=[\"flask\"]\n", "uv.lock": "U"}, "uv.lock", "U", "", nil},
		{"pyproject only", map[string]string{"pyproject.toml": "[project]\nname=\"a\"\ndependencies=[\"flask\"]\n"}, "", "", "Run uv lock, commit uv.lock", nil},
		{"requirements", map[string]string{
			"requirements.txt": "# comment\nFlask>=1.0  # why\nJinja2 == 2.11.2 ; python_version > '3'\nuvicorn[standard]==0.30.0 \\\n  --hash=sha256:abc\n--index-url https://u:secret@x/simple\n-r more/dev.txt\n-c pins.txt\nwerkzeug\ndjango==4.*\ngit+https://u:secret@example.com/x.git#egg=x\nzope.interface==5\n",
			"more/dev.txt":     "six==1.16.0\n",
			"pins.txt":         "werkzeug==3.0.1\nunused==1\n"},
			"requirements.txt", "jinja2==2.11.2\nuvicorn==0.30.0\nsix==1.16.0\nwerkzeug==3.0.1\nzope-interface==5\n", "", []string{"flask", "django", "a URL or path"}},
		{"empty requirements", map[string]string{"requirements.txt": "# none\n"}, "", "", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := Packages(tree(t, tt.files))
			if err != nil {
				t.Fatal(err)
			}
			if p.File != tt.file || string(p.Content) != tt.content || p.Unreadable || !reflect.DeepEqual(p.Unpinned, tt.loose) || (tt.missing == "") != (p.Missing == "") || !strings.Contains(p.Missing, tt.missing) {
				t.Errorf("%+v, content %q", p, p.Content)
			}
		})
	}
}

func TestPackagesDoesNotFollowLinksOutOfTheApp(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "host-file")
	if err := os.WriteFile(outside, []byte("six==1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := tree(t, map[string]string{"package.json": needsLodash})
	if err := os.Symlink(outside, filepath.Join(dir, "package-lock.json")); err != nil {
		t.Fatal(err)
	}
	// The builder doesn't count a link as a lockfile either.
	if p, err := Packages(dir); err != nil || p.Missing == "" || len(p.Content) > 0 {
		t.Errorf("linked lockfile: %+v, %v", p, err)
	}
	for name, dir := range map[string]string{"include outside": tree(t, map[string]string{"requirements.txt": "-r ../../x.txt\n"}), "include loop": tree(t, map[string]string{"requirements.txt": "-r requirements.txt\n"})} {
		if p, err := Packages(dir); err != nil || !p.Unreadable || len(p.Content) > 0 {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
}

// TestDependencyScan runs the real scanner on each lockfile format, against a
// small made-up database.
func TestDependencyScan(t *testing.T) {
	scanner, err := exec.LookPath("osv-scanner")
	if err != nil {
		if os.Getenv("OSV_SCANNER_REQUIRED") == "1" {
			t.Fatal("osv-scanner is required here but not installed")
		}
		t.Skip("osv-scanner not installed")
	}
	data := t.TempDir()
	advisory := func(id, ecosystem, name, severity, fixed string) map[string]any {
		events := []map[string]string{{"introduced": "0"}}
		if fixed != "" {
			events = append(events, map[string]string{"fixed": fixed})
		}
		kind := "SEMVER"
		if ecosystem == "PyPI" {
			kind = "ECOSYSTEM"
		}
		return map[string]any{"schema_version": "1.7.0", "id": id, "modified": "2026-01-01T00:00:00Z", "published": "2026-01-01T00:00:00Z", "summary": id,
			"affected":          []any{map[string]any{"package": map[string]string{"ecosystem": ecosystem, "name": name}, "ranges": []any{map[string]any{"type": kind, "events": events}}}},
			"database_specific": map[string]string{"severity": severity}}
	}
	database := map[string][]map[string]any{
		"npm":  {advisory("GHSA-aaaa-aaaa-aaaa", "npm", "lodash", "CRITICAL", "4.17.21"), advisory("MAL-2026-1", "npm", "evil-pkg", "", ""), advisory("GHSA-bbbb-bbbb-bbbb", "npm", "qs", "MODERATE", "6.9.0")},
		"PyPI": {advisory("GHSA-cccc-cccc-cccc", "PyPI", "jinja2", "CRITICAL", "3.1.6")},
	}
	for ecosystem, list := range database {
		dir := filepath.Join(data, "osv-scalibr", ecosystem)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "all.zip"))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for _, a := range list {
			w, err := z.Create(fmt.Sprintf("%s.json", a["id"]))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.NewEncoder(w).Encode(a); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	c := &checks.Checker{Policy: checks.Policy{Secrets: checks.Off, Dependencies: checks.Block, SignIn: checks.Off, Owner: checks.Off},
		Packages: checks.NewOSVScanner(scanner, &checks.VulnerabilityDatabase{Dir: data})}

	npmLock := func(packages string) string {
		return `{"name":"a","version":"1.0.0","lockfileVersion":3,"packages":{"":{"name":"a","version":"1.0.0"}` + packages + `}}`
	}
	const oldLodash = `,"node_modules/lodash":{"version":"4.17.15"}`
	tests := []struct {
		name  string
		files map[string]string
		want  string
		says  string
	}{
		{"npm", map[string]string{"package.json": needsLodash, "package-lock.json": npmLock(oldLodash)}, models.CheckBlocked, "lodash 4.17.15 has a critical vulnerability (GHSA-aaaa-aaaa-aaaa): update to 4.17.21 or later"},
		{"hidden by the repository", map[string]string{"package.json": needsLodash, "package-lock.json": npmLock(oldLodash), ".gitignore": "package-lock.json\n",
			"osv-scanner.toml": "[[PackageOverrides]]\necosystem = \"npm\"\nignore = true\n"}, models.CheckBlocked, "lodash 4.17.15"},
		{"npm shrinkwrap", map[string]string{"package.json": needsLodash, "npm-shrinkwrap.json": npmLock(oldLodash)}, models.CheckBlocked, "lodash 4.17.15"},
		{"npm updated", map[string]string{"package.json": needsLodash, "package-lock.json": npmLock(`,"node_modules/lodash":{"version":"4.17.21"}`)}, models.CheckPassed, ""},
		{"npm development only", map[string]string{"package.json": needsLodash, "package-lock.json": npmLock(`,"node_modules/lodash":{"version":"4.17.15","dev":true}`)}, models.CheckPassed, "1 critical"},
		{"malicious in development", map[string]string{"package.json": needsLodash, "package-lock.json": npmLock(`,"node_modules/evil-pkg":{"version":"1.0.0","dev":true}`)}, models.CheckBlocked, "evil-pkg 1.0.0 is a known malicious package (MAL-2026-1)"},
		{"moderate", map[string]string{"package.json": needsLodash, "package-lock.json": npmLock(`,"node_modules/qs":{"version":"6.7.0"}`)}, models.CheckPassed, "1 moderate"},
		{"damaged lockfile", map[string]string{"package.json": needsLodash, "package-lock.json": `{"name": broken`}, models.CheckBlocked, "did not finish"},
		{"empty lockfile", map[string]string{"package.json": needsLodash, "package-lock.json": npmLock("")}, models.CheckBlocked, "found no packages"},
		{"pnpm", map[string]string{"package.json": needsLodash, "pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      lodash:\n        specifier: ^4\n        version: 4.17.15\npackages:\n  lodash@4.17.15:\n    resolution: {integrity: sha512-x}\nsnapshots:\n  lodash@4.17.15: {}\n"}, models.CheckBlocked, "lodash 4.17.15"},
		{"yarn 1", map[string]string{"package.json": needsLodash, "yarn.lock": "# yarn lockfile v1\n\n\nlodash@^4:\n  version \"4.17.15\"\n  resolved \"https://registry.yarnpkg.com/lodash/-/lodash-4.17.15.tgz#x\"\n"}, models.CheckBlocked, "lodash 4.17.15"},
		{"yarn 4", map[string]string{"package.json": needsLodash, "yarn.lock": "__metadata:\n  version: 8\n\n\"lodash@npm:^4\":\n  version: 4.17.15\n  resolution: \"lodash@npm:4.17.15\"\n  languageName: node\n  linkType: hard\n"}, models.CheckBlocked, "lodash 4.17.15"},
		{"uv", map[string]string{"pyproject.toml": "[project]\nname=\"a\"\nversion=\"1\"\ndependencies=[\"jinja2\"]\n", "uv.lock": "version = 1\nrequires-python = \">=3.12\"\n\n[[package]]\nname = \"jinja2\"\nversion = \"2.11.2\"\nsource = { registry = \"https://pypi.org/simple\" }\n"}, models.CheckBlocked, "jinja2 2.11.2 has a critical vulnerability (GHSA-cccc-cccc-cccc): update to 3.1.6"},
		{"requirements", map[string]string{"requirements.txt": "Jinja2==2.11.2\nflask>=1.0\n"}, models.CheckBlocked, "flask"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := tree(t, tt.files)
			o := c.Run(context.Background(), &models.Project{}, &models.Deployment{}, dir, sourcePackages(dir, ""))
			if len(o.Results) != 1 || o.Results[0].Result != tt.want || !strings.Contains(o.Results[0].Message, tt.says) {
				t.Errorf("got %+v, want %s with %q", o.Results, tt.want, tt.says)
			}
		})
	}
}

func TestSourcePackagesInASubdirectory(t *testing.T) {
	dir := tree(t, map[string]string{"web/package.json": needsLodash, "web/yarn.lock": "Y", "package-lock.json": "other"})
	if p := sourcePackages(dir, "web"); p == nil || p.File != "web/yarn.lock" {
		t.Errorf("%+v", p)
	}
	if p := sourcePackages(dir, "missing"); p != nil {
		t.Errorf("a missing directory: %+v", p)
	}
}
