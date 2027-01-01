package builder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspect(t *testing.T) {
	const listens = "app.listen(process.env.PORT)"
	pkg := func(rest string) string { return `{"scripts":{"start":"node server.js"}` + rest + `}` }
	const pnpm = `,"packageManager":"pnpm@10.0.0","dependencies":{"hono":"4"}`
	const berry = `,"packageManager":"yarn@4.0.0","dependencies":{"hono":"4"}`
	for name, c := range map[string]struct {
		files   map[string]string
		problem string // "" when it can deploy
		warning string // "" when there is none
	}{
		"good app":           {map[string]string{"package.json": pkg(""), "package-lock.json": "{}", "server.js": listens}, "", ""},
		"no package.json":    {map[string]string{"notes.txt": ""}, "no package.json found", ""},
		"start command":      {map[string]string{"package.json": `{"scripts":{"start":"next start"}}`}, `the start script "next start" can't run`, ""},
		"manifest typo":      {map[string]string{"package.json": pkg(""), "server.js": listens, "app2it.toml": "[runn]\nentry = \"x\"\n"}, "unknown setting(s) runn", ""},
		"no entry":           {map[string]string{"package.json": pkg(""), "package-lock.json": "{}", "x.js": listens}, "the entry file server.js doesn't exist", ""},
		"entry from a build": {map[string]string{"package.json": `{"scripts":{"build":"tsc","start":"node dist/server.js"}}`, "package-lock.json": "{}", "server.ts": listens}, "", ""},
		"entry from install": {map[string]string{"package.json": `{"scripts":{"postinstall":"tsc","start":"node dist/server.js"}}`, "package-lock.json": "{}", "server.ts": listens}, "", "unless the postinstall script makes it"},
		"no npm lockfile":    {map[string]string{"package.json": pkg(""), "server.js": listens}, "", "no package-lock.json"},
		"no pnpm lockfile":   {map[string]string{"package.json": pkg(pnpm), "server.js": listens}, "no pnpm-lock.yaml", ""},
		"no yarn 4 lockfile": {map[string]string{"package.json": pkg(berry), "server.js": listens, ".yarnrc.yml": "nodeLinker: node-modules\n"}, "no yarn.lock", "no portable prune"},
		"no yarn 1 lockfile": {map[string]string{"package.json": pkg(strings.ReplaceAll(berry, "4.0.0", "1.22.0")), "server.js": listens}, "", "no yarn.lock"},
		"no port":            {map[string]string{"package.json": pkg(""), "package-lock.json": "{}", "server.js": "app.listen(8080)"}, "", "process.env.PORT"},
		"localhost":          {map[string]string{"package.json": pkg(""), "package-lock.json": "{}", "server.js": "app.listen(process.env.PORT, 'localhost')"}, "", "server.js listens on localhost"},
		"websockets":         {map[string]string{"package.json": pkg(`,"dependencies":{"ws":"8","socket.io":"4"}`), "package-lock.json": "{}", "server.js": listens}, "", "it uses ws, socket.io"},
		"python":             {map[string]string{"requirements.txt": "fastapi==0.1\n", "main.py": "app = 1\n"}, "", ""},
		"python no entry":    {map[string]string{"requirements.txt": "fastapi==0.1\n", "app2it.toml": "[run]\nentry = \"web:app\"\n"}, "there is no web.py", ""},
		"python websockets":  {map[string]string{"requirements.txt": "Flask_Sock>=0.7\n", "main.py": "app = 1\n"}, "", "it uses flask-sock"},
		"static":             {map[string]string{"index.html": ""}, "", ""},
		"static, no dir":     {map[string]string{"app2it.toml": "[static]\ndir = \"public\"\n"}, "[static] dir public doesn't exist", ""},
		"binary, not there":  {map[string]string{"app2it.toml": "[run]\ntype = \"binary\"\nbinary = \"bin/server\"\n"}, "the binary bin/server doesn't exist", "linux/arm64"},
	} {
		t.Run(name, func(t *testing.T) {
			p := Inspect(writeTree(t, c.files))
			for _, x := range []struct {
				kind string
				got  []string
				want string
			}{{"problems", p.Problems, c.problem}, {"warnings", p.Warnings, c.warning}} {
				if all := strings.Join(x.got, "\n"); (all == "") != (x.want == "") || !strings.Contains(all, x.want) {
					t.Errorf("%s = %q, want %q", x.kind, x.got, x.want)
				}
			}
		})
	}
}

func TestInspectSkipsInstalledPackagesAndLinks(t *testing.T) {
	dir := writeTree(t, map[string]string{"package.json": `{"main":"server.js"}`, "package-lock.json": "{}", "server.js": "process.env.PORT",
		"node_modules/x/index.js": "s.listen(1, 'localhost')"})
	outside := filepath.Join(t.TempDir(), "outside.js")
	if err := os.WriteFile(outside, []byte("s.listen(1, 'localhost')"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.js")); err != nil {
		t.Fatal(err)
	}
	if p := Inspect(dir); len(p.Problems)+len(p.Warnings) != 0 {
		t.Fatalf("%+v", p)
	}
}
