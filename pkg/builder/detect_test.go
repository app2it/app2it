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
		name      string
		files     map[string]string
		steps     string
		start     string
		warnings  int
		wantError bool
	}{
		{
			name:  "lockfile, build and start scripts",
			files: map[string]string{"package.json": `{"scripts":{"build":"tsc","start":"node dist/server.js"}}`, "package-lock.json": "{}", "src/server.ts": listens},
			steps: "npm ci|npm run build|npm prune --omit=dev", start: "npm start",
		},
		{
			name:  "no lockfile, main field",
			files: map[string]string{"package.json": `{"main":"app/main.js"}`, "app/main.js": listens},
			steps: "npm install|npm prune --omit=dev", start: "node app/main.js", warnings: 1,
		},
		{
			name:  "conventional entry file, no PORT",
			files: map[string]string{"package.json": `{}`, "package-lock.json": "{}", "index.js": "listen(8080)"},
			steps: "npm ci|npm prune --omit=dev", start: "node index.js", warnings: 1,
		},
		{name: "PORT only in node_modules", files: map[string]string{"package.json": `{}`, "package-lock.json": "{}", "server.js": "", "node_modules/x/i.js": listens},
			steps: "npm ci|npm prune --omit=dev", start: "node server.js", warnings: 1},
		{name: "no package.json", files: map[string]string{"main.go": "package main"}, wantError: true},
		{name: "yarn", files: map[string]string{"package.json": `{"scripts":{"start":"x"}}`, "yarn.lock": ""}, wantError: true},
		{name: "no start", files: map[string]string{"package.json": `{"scripts":{"build":"x"}}`}, wantError: true},
		{name: "bad json", files: map[string]string{"package.json": `{`}, wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := Detect(writeFiles(t, tt.files))
			if tt.wantError {
				if err == nil {
					t.Fatalf("expected error, got plan %+v", plan)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(stepCmds(plan), "|"); got != tt.steps {
				t.Errorf("steps = %q, want %q", got, tt.steps)
			}
			if got := strings.Join(plan.Start, " "); got != tt.start {
				t.Errorf("start = %q, want %q", got, tt.start)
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

func TestLocalExecutorRunsNpm(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm not installed")
	}
	dir := writeFiles(t, map[string]string{
		"package.json": `{"name":"t","version":"1.0.0","scripts":{"build":"node -e \"require('fs').writeFileSync('built.txt', process.env.GREETING)\""}}`,
	})
	plan, err := Detect(writeFiles(t, map[string]string{"package.json": `{"scripts":{"build":"x","start":"x"}}`}))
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
	if _, err := os.Stat(filepath.Join(dir, ".appit-home")); err == nil {
		t.Error("temporary HOME left behind")
	}
}

func TestLocalExecutorFailureAndTimeout(t *testing.T) {
	dir := t.TempDir()
	var log bytes.Buffer
	exe := &LocalExecutor{}

	err := exe.Run(context.Background(), BuildSpec{Dir: dir, Steps: []Step{
		{"build", []string{"sh", "-c", "echo boom; exit 3"}},
		{"never", []string{"sh", "-c", "touch ran"}},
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
		{"build", []string{"sh", "-c", "sleep 30 & sleep 30; wait"}},
	}}, &log)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("cancellation took %s; the process tree was not killed", elapsed)
	}
}
