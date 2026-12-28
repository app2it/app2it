package builder

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func stepCmds(p *Plan) []string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, s.String())
	}
	return out
}

func TestDetect(t *testing.T) {
	const listens = "require('http').createServer().listen(process.env.PORT || 3000)"
	tests := []struct {
		name     string
		files    map[string]string
		pm       string
		steps    string
		entry    string
		warnings int
		wantErr  string
	}{
		{
			name:  "npm lockfile, build, node start script",
			files: map[string]string{"package.json": `{"scripts":{"build":"tsc","start":"node dist/server.js"}}`, "package-lock.json": "{}", "src/server.ts": listens},
			pm:    "npm", steps: "npm ci|npm run build|npm prune --omit=dev", entry: "dist/server.js",
		},
		{
			name:  "no lockfile, main field",
			files: map[string]string{"package.json": `{"main":"./app/main.js"}`, "app/main.js": listens},
			pm:    "npm", steps: "npm install|npm prune --omit=dev", entry: "app/main.js", warnings: 1,
		},
		{
			name:  "conventional entry file, no PORT",
			files: map[string]string{"package.json": `{}`, "package-lock.json": "{}", "index.js": "listen(8080)"},
			pm:    "npm", steps: "npm ci|npm prune --omit=dev", entry: "index.js", warnings: 1,
		},
		{
			name:  "node flags warn",
			files: map[string]string{"package.json": `{"scripts":{"start":"node --enable-source-maps server.js"}}`, "package-lock.json": "{}", "server.js": listens},
			pm:    "npm", steps: "npm ci|npm prune --omit=dev", entry: "server.js", warnings: 1,
		},
		{
			name: "app2it.toml overrides build and entry",
			files: map[string]string{"package.json": `{"scripts":{"build":"tsc","start":"next start"}}`, "package-lock.json": "{}",
				"app2it.toml": "[project]\nname = \"x\"\n[build]\ncommand = \"npm run compile\"\n[run]\nentry = \"out/index.mjs\"\n", "s.js": listens},
			pm: "npm", steps: "npm ci|sh -c npm run compile|npm prune --omit=dev", entry: "out/index.mjs",
		},
		{
			name:  "pnpm",
			files: map[string]string{"package.json": `{"scripts":{"build":"vite build"}}`, "pnpm-lock.yaml": "", "server.js": listens},
			pm:    "pnpm", steps: "corepack pnpm install --frozen-lockfile|corepack pnpm run build|corepack pnpm prune --prod", entry: "server.js",
		},
		{
			name:  "yarn classic",
			files: map[string]string{"package.json": `{}`, "yarn.lock": "", "server.js": listens},
			pm:    "yarn", steps: "corepack yarn install --frozen-lockfile", entry: "server.js", warnings: 1,
		},
		{
			name:  "yarn berry with node_modules linker",
			files: map[string]string{"package.json": `{"packageManager":"yarn@4.5.0"}`, "yarn.lock": "", ".yarnrc.yml": "nodeLinker: node-modules\n", "server.js": listens},
			pm:    "yarn", steps: "corepack yarn install --immutable", entry: "server.js", warnings: 1,
		},
		{
			name:  "packageManager field wins over lockfiles",
			files: map[string]string{"package.json": `{"packageManager":"pnpm@9.0.0"}`, "package-lock.json": "{}", "server.js": listens},
			pm:    "pnpm", steps: "corepack pnpm install --frozen-lockfile|corepack pnpm prune --prod", entry: "server.js",
		},
		{name: "no package.json", files: map[string]string{"main.go": "package main"}, wantErr: "no package.json"},
		{name: "yarn pnp", files: map[string]string{"package.json": `{}`, "yarn.lock": "", ".yarnrc.yml": "enableTelemetry: false\n"}, wantErr: "Plug'n'Play"},
		{name: "bun", files: map[string]string{"package.json": `{}`, "bun.lock": ""}, wantErr: "bun"},
		{name: "start script is not node <file>", files: map[string]string{"package.json": `{"scripts":{"start":"next start"}}`}, wantErr: "[run] entry"},
		{name: "start script with shell", files: map[string]string{"package.json": `{"scripts":{"start":"node a.js && node b.js"}}`}, wantErr: "[run] entry"},
		{name: "no entry", files: map[string]string{"package.json": `{"scripts":{"build":"x"}}`}, wantErr: "no entry file"},
		{name: "entry escapes project", files: map[string]string{"package.json": `{}`, "app2it.toml": "[run]\nentry = \"../x.js\"\n"}, wantErr: "inside the project"},
		{name: "unknown manifest key", files: map[string]string{"package.json": `{}`, "server.js": "", "app2it.toml": "[build]\ncmd = \"x\"\n"}, wantErr: "build.cmd"},
		{name: "bad json", files: map[string]string{"package.json": `{`}, wantErr: "parse package.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := Detect(writeFiles(t, tt.files))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to mention %q (plan %+v)", err, tt.wantErr, plan)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(stepCmds(plan), "|"); got != tt.steps {
				t.Errorf("steps = %q, want %q", got, tt.steps)
			}
			if plan.PackageManager != tt.pm || plan.Entry != tt.entry {
				t.Errorf("pm=%q entry=%q, want %q %q", plan.PackageManager, plan.Entry, tt.pm, tt.entry)
			}
			if len(plan.Warnings) != tt.warnings {
				t.Errorf("warnings = %v, want %d", plan.Warnings, tt.warnings)
			}
		})
	}
	if _, err := Detect(writeFiles(t, map[string]string{"x": ""})); !errors.Is(err, ErrUnsupported) {
		t.Errorf("err = %v, want ErrUnsupported", err)
	}
}

func TestCheckEntry(t *testing.T) {
	dir := writeFiles(t, map[string]string{"dist/server.js": ""})
	if err := CheckEntry(dir, &Plan{Entry: "dist/server.js"}); err != nil {
		t.Fatal(err)
	}
	if err := CheckEntry(dir, &Plan{Entry: "dist/missing.js"}); err == nil {
		t.Fatal("missing entry should fail")
	}
}

func TestLocalExecutorRunsNpm(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm not installed")
	}
	dir := writeFiles(t, map[string]string{
		"package.json": `{"name":"t","version":"1.0.0","scripts":{"build":"node -e \"require('fs').writeFileSync('built.txt', process.env.GREETING)\""}}`,
	})
	plan, err := Detect(writeFiles(t, map[string]string{"package.json": `{"scripts":{"build":"x"}}`, "index.js": ""}))
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	exe := &LocalExecutor{CacheDir: t.TempDir()}
	if err := exe.Run(context.Background(), BuildSpec{Dir: dir, Steps: plan.Steps, Env: []string{"GREETING=hello", "PATH=/nonexistent"}}, &log); err != nil {
		t.Fatalf("build failed: %v\n%s", err, log.String())
	}
	if b, err := os.ReadFile(filepath.Join(dir, "built.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("build output %q, %v (project env should reach the build; PATH must not be overridable)\n%s", b, err, log.String())
	}
	if !strings.Contains(log.String(), "$ npm run build") || !strings.Contains(log.String(), "# build finished") {
		t.Errorf("log missing step markers:\n%s", log.String())
	}
	if _, err := os.Stat(filepath.Join(dir, ".app2it-home")); err == nil {
		t.Error("temporary HOME left behind")
	}
}

func TestLocalExecutorFailureAndTimeout(t *testing.T) {
	dir := t.TempDir()
	var log bytes.Buffer
	exe := &LocalExecutor{}

	err := exe.Run(context.Background(), BuildSpec{Dir: dir, Steps: []Step{
		{Name: "build", Cmd: []string{"sh", "-c", "echo boom; exit 3"}},
		{Name: "never", Cmd: []string{"sh", "-c", "touch ran"}},
	}}, &log)
	if err == nil || !strings.Contains(err.Error(), "build step failed") || !strings.Contains(log.String(), "boom") {
		t.Fatalf("err = %v, log:\n%s", err, log.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("steps after a failure must not run")
	}

	// Cancellation kills the whole process tree, including backgrounded children.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = exe.Run(ctx, BuildSpec{Dir: dir, Steps: []Step{
		{Name: "build", Cmd: []string{"sh", "-c", "sleep 30 & sleep 30; wait"}},
	}}, &log)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("cancellation took %s; the process tree was not killed", elapsed)
	}
}

func TestLoadManifestRefusesTheRetiredName(t *testing.T) {
	write := func(dir, name, branch string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("[build]\ncommand = \""+branch+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	write(dir, "appit.toml", "old")
	if _, err := LoadManifest(dir); err == nil || !strings.Contains(err.Error(), "rename it to app2it.toml") {
		t.Fatalf("appit.toml alone: err = %v, want a rename message", err)
	}
	write(dir, ManifestFile, "new")
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Build.Command; got != "new" {
		t.Errorf("both files: command = %q, want app2it.toml's", got)
	}
}
