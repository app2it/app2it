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

	"github.com/appit-platform/appit/internal/container"
)

func containerExecutor(t *testing.T) *ContainerExecutor {
	t.Helper()
	rt := container.Detect()
	if rt == "" {
		t.Skip("no container runtime available")
	}
	// The cache directory does not exist yet, as on a fresh install.
	return &ContainerExecutor{Runtime: rt, CPUs: "2", Memory: "2G", CacheDir: filepath.Join(t.TempDir(), "cache", "nested")}
}

func TestContainerExecutorBuildsForLinuxArm64(t *testing.T) {
	exe := containerExecutor(t)
	dir := writeFiles(t, map[string]string{
		"package.json": `{"name":"t","version":"1.0.0","scripts":{"build":"node -e \"require('fs').writeFileSync('built.txt', process.platform+' '+process.arch+' '+process.env.GREETING)\""}}`,
	})
	plan := &Plan{Steps: []Step{{"install", []string{"npm", "install", "--no-audit", "--no-fund"}}, {"build", []string{"npm", "run", "build"}}}}

	var log bytes.Buffer
	err := exe.Run(context.Background(), BuildSpec{Dir: dir, Steps: plan.Steps, Env: []string{"GREETING=hi", "HOME=/nope"}}, &log)
	if err != nil {
		t.Fatalf("build failed: %v\n%s", err, log.String())
	}
	b, err := os.ReadFile(filepath.Join(dir, "built.txt"))
	if err != nil || string(b) != "linux arm64 hi" {
		t.Fatalf("built.txt = %q, %v (want a linux arm64 build that sees project env)\n%s", b, err, log.String())
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("build output must be removable by the host user: %v", err)
	}
}

func TestContainerExecutorFailureAndTimeout(t *testing.T) {
	exe := containerExecutor(t)
	dir := t.TempDir()

	var log bytes.Buffer
	err := exe.Run(context.Background(), BuildSpec{Dir: dir, Steps: []Step{
		{"build", []string{"sh", "-c", "echo boom; exit 3"}},
		{"never", []string{"sh", "-c", "touch ran"}},
	}}, &log)
	if err == nil || !strings.Contains(log.String(), "boom") {
		t.Fatalf("err = %v\n%s", err, log.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("steps after a failure must not run")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	err = exe.Run(ctx, BuildSpec{Dir: dir, Steps: []Step{{"build", []string{"sleep", "120"}}}}, &log)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
	out, _ := exec.Command(exe.Runtime, "ls").CombinedOutput()
	if strings.Contains(string(out), "appit-build-") {
		t.Fatalf("build container still running after timeout:\n%s", out)
	}
}

// TestContainerExecutorPackageManagers builds real pnpm and yarn projects
// through corepack inside the Lambda build image.
func TestContainerExecutorPackageManagers(t *testing.T) {
	exe := containerExecutor(t)
	cases := []struct {
		name, packageManager, lockCmd string
		extra                         map[string]string
	}{
		{"pnpm", "pnpm@9.15.0", "corepack pnpm install --lockfile-only", nil},
		{"yarn classic", "yarn@1.22.22", "corepack yarn install", nil},
		{"yarn berry", "yarn@4.5.3", "corepack yarn install", map[string]string{".yarnrc.yml": "nodeLinker: node-modules\n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"package.json": `{"name":"t","version":"1.0.0","packageManager":"` + tc.packageManager + `",` +
					`"scripts":{"build":"node -e \"require('fs').writeFileSync('built.txt','ok')\""}}`,
				"server.js": "require('http').createServer().listen(process.env.PORT)",
			}
			for k, v := range tc.extra {
				files[k] = v
			}
			dir := writeFiles(t, files)
			var log bytes.Buffer
			// Generate the lockfile a real project would have committed.
			// Yarn 2+ refuses to create a lockfile when CI=true, which builds always set.
			lockEnv := []string{"YARN_ENABLE_IMMUTABLE_INSTALLS=false"}
			if err := exe.Run(context.Background(), BuildSpec{Dir: dir, Env: lockEnv, Steps: []Step{{"lock", []string{"sh", "-c", tc.lockCmd}}}}, &log); err != nil {
				t.Fatalf("generate lockfile: %v\n%s", err, log.String())
			}
			plan, err := Detect(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := exe.Run(context.Background(), BuildSpec{Dir: dir, Steps: plan.Steps}, &log); err != nil {
				t.Fatalf("build: %v\n%s", err, log.String())
			}
			if b, err := os.ReadFile(filepath.Join(dir, "built.txt")); err != nil || string(b) != "ok" {
				t.Fatalf("build output %q, %v\n%s", b, err, log.String())
			}
		})
	}
}
