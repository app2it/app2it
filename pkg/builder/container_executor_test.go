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

	"github.com/app2it/app2it/internal/container"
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
		"package.json": `{"name":"t","version":"1.0.0","scripts":{"build":"node build.js","start":"node dist/server.js"}}`,
		"build.js": `const fs = require('fs');
fs.mkdirSync('dist');
fs.writeFileSync('built.txt', process.platform+' '+process.arch+' '+process.env.GREETING);
fs.writeFileSync('dist/server.js', "const http = require('http'); const greeting = " + JSON.stringify(process.env.GREETING) + "; module.exports = http.createServer((req, res) => res.end(process.platform+' '+process.arch+' '+greeting)).listen(process.env.PORT);\n");`,
	})
	plan, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	err = exe.Run(context.Background(), BuildSpec{Dir: dir, Steps: plan.Steps, Env: []string{"GREETING=hi", "HOME=/nope"}}, &log)
	if err != nil {
		t.Fatalf("build failed: %v\n%s", err, log.String())
	}
	b, err := os.ReadFile(filepath.Join(dir, "built.txt"))
	if err != nil || string(b) != "linux arm64 hi" {
		t.Fatalf("built.txt = %q, %v (want a linux arm64 build that sees project env)\n%s", b, err, log.String())
	}
	if err := CheckEntry(dir, plan); err != nil {
		t.Fatal(err)
	}
	// Import the generated entry in a fresh Linux arm64 container and make
	// a real HTTP request. The build's output, not just the build script,
	// must run on the target platform after install/build/prune.
	runtimeCheck := `const assert = require('assert'); const http = require('http');
const server = require('./dist/server.js');
server.on('listening', () => {
  http.get('http://127.0.0.1:'+server.address().port, response => {
    let body=''; response.on('data', chunk => body += chunk);
    response.on('end', () => { assert.strictEqual(response.statusCode,200); assert.strictEqual(body,'linux arm64 hi'); console.log('built app HTTP 200: '+body); server.close(); });
  }).on('error', error => { throw error; });
});`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exe.Run(ctx, BuildSpec{Dir: dir, Env: []string{"PORT=0"}, Steps: []Step{{Name: "runtime check", Cmd: []string{"node", "-e", runtimeCheck}}}}, &log); err != nil {
		t.Fatalf("built app failed on Linux arm64: %v\n%s", err, log.String())
	}
	if !strings.Contains(log.String(), "built app HTTP 200: linux arm64 hi") {
		t.Fatalf("missing runtime evidence:\n%s", log.String())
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
		{Name: "build", Cmd: []string{"sh", "-c", "echo boom; exit 3"}},
		{Name: "never", Cmd: []string{"sh", "-c", "touch ran"}},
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
	err = exe.Run(ctx, BuildSpec{Dir: dir, Steps: []Step{{Name: "build", Cmd: []string{"sleep", "120"}}}}, &log)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
	out, _ := exec.Command(exe.Runtime, "ls").CombinedOutput()
	if strings.Contains(string(out), "app2it-build-") {
		t.Fatalf("build container still running after timeout:\n%s", out)
	}
}

// TestContainerExecutorPackageManagers builds real pnpm and yarn projects
// through corepack inside each Node version's Lambda build image.
func TestContainerExecutorPackageManagers(t *testing.T) {
	exe := containerExecutor(t)
	cases := []struct {
		name, packageManager, lockCmd string
		extra                         map[string]string
	}{
		{"pnpm", "pnpm@9.15.0", "pnpm install --lockfile-only", nil},
		{"yarn classic", "yarn@1.22.22", "yarn install", nil},
		{"yarn berry", "yarn@4.5.3", "yarn install", map[string]string{".yarnrc.yml": "nodeLinker: node-modules\n"}},
	}
	for _, node := range nodeVersions {
		for _, tc := range cases {
			t.Run("node "+node+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				exe := *exe
				exe.CacheDir = t.TempDir()
				files := map[string]string{
					"package.json": `{"name":"t","version":"1.0.0","packageManager":"` + tc.packageManager + `","devEngines":{"packageManager":{"name":"` + strings.Split(tc.packageManager, "@")[0] + `","onFail":"error"}},"engines":{"node":"` + node + `.x"},` +
						`"dependencies":{"ms":"2.1.3"},"scripts":{"build":"node -e \"require('fs').writeFileSync('built.txt',process.versions.node)\""}}`,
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
				if err := exe.Run(context.Background(), BuildSpec{Dir: dir, Env: lockEnv, Runtime: lambdaRuntime(node), Steps: []Step{{Name: "lock", Cmd: append(corepack(node), strings.Fields(tc.lockCmd)...)}}}, &log); err != nil {
					t.Fatalf("generate lockfile: %v\n%s", err, log.String())
				}
				plan, err := Detect(dir)
				if err != nil {
					t.Fatal(err)
				}
				if err := exe.Run(context.Background(), BuildSpec{Dir: dir, Runtime: plan.LambdaRuntime, Steps: plan.Steps}, &log); err != nil {
					t.Fatalf("build: %v\n%s", err, log.String())
				}
				if err := removePnpmStore(dir); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(dir, pnpmStore)); !os.IsNotExist(err) {
					t.Errorf("the pnpm store is still in the bundle: %v", err)
				}
				if err := exe.Run(context.Background(), BuildSpec{Dir: dir, Runtime: plan.LambdaRuntime, Steps: []Step{{Name: "load", Cmd: []string{"node", "-e", "require('ms')"}}}}, &log); err != nil {
					t.Errorf("dependencies don't load without the store: %v\n%s", err, log.String())
				}
				if b, err := os.ReadFile(filepath.Join(dir, "built.txt")); err != nil || !strings.HasPrefix(string(b), node+".") {
					t.Fatalf("build output %q, %v\n%s", b, err, log.String())
				}
			})
		}
	}
}
