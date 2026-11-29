package builder

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDetectStaticAndBinary(t *testing.T) {
	plain, err := Detect(writeTree(t, map[string]string{"index.html": "<h1>hi</h1>"}))
	if err != nil || plain.Runtime != "static" || plain.StaticDir != "." || plain.Entry != RuntimeEntry || len(plain.Steps) != 0 {
		t.Fatalf("plain site = %+v, %v", plain, err)
	}
	vite, err := Detect(writeTree(t, map[string]string{
		"package.json": `{"scripts":{"build":"vite build"}}`, "package-lock.json": "{}",
		"app2it.toml": "[static]\ndir = \"dist\"\nspa = true\n"}))
	if err != nil || vite.Runtime != "static" || vite.StaticDir != "dist" || !vite.SPA || len(vite.Steps) != 2 || vite.PackageManager != "npm" {
		t.Fatalf("vite site = %+v, %v", vite, err)
	}
	bin, err := Detect(writeTree(t, map[string]string{"go.mod": "module x", "app2it.toml": "[run]\nbinary = \"bin/server\"\n[build]\ncommand = \"make\"\n"}))
	if err != nil || bin.Runtime != "binary" || bin.Binary != "bin/server" || len(bin.Steps) != 1 || bin.Steps[0].Cmd[2] != "make" {
		t.Fatalf("binary = %+v, %v", bin, err)
	}
	for name, toml := range map[string]string{
		"unknown type":        "[run]\ntype = \"python\"\n",
		"binary without path": "[run]\ntype = \"binary\"\n",
		"escaping binary":     "[run]\nbinary = \"../x\"\n",
		"escaping static":     "[static]\ndir = \"../\"\n",
		"entry with static":   "[run]\ntype = \"static\"\nentry = \"x.js\"\n",
	} {
		if _, err := Detect(writeTree(t, map[string]string{"app2it.toml": toml, "index.html": "x"})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Detect(writeTree(t, map[string]string{"README.md": "x"})); err == nil || !strings.Contains(err.Error(), "static sites") {
		t.Fatalf("unsupported project error = %v", err)
	}
}

func TestPrepareRuntime(t *testing.T) {
	dir := writeTree(t, map[string]string{"bin/server": "#!/bin/sh\n"})
	plan := &Plan{Runtime: "binary", Binary: "bin/server", Entry: RuntimeEntry}
	if err := PrepareRuntime(dir, plan); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(filepath.Join(dir, "bin", "server")); info.Mode().Perm()&0o111 == 0 {
		t.Fatal("binary not made executable")
	}
	if err := CheckEntry(dir, plan); err != nil {
		t.Fatal(err)
	}
	if err := PrepareRuntime(dir, &Plan{Runtime: "binary", Binary: "bin/missing"}); err == nil {
		t.Fatal("missing binary accepted")
	}
	if err := PrepareRuntime(dir, &Plan{Runtime: "static", StaticDir: "dist"}); err == nil {
		t.Fatal("missing static dir accepted")
	}
	nodePlan := &Plan{Runtime: "nodejs", Entry: "server.js"}
	if err := PrepareRuntime(dir, nodePlan); err != nil {
		t.Fatal(err)
	}
}

// startNode imports the prepared entry like the Web Functions runtime does
// and returns the base URL once the import has finished.
func startNode(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	entry := filepath.Join(dir, filepath.FromSlash(RuntimeEntry))
	cmd := exec.Command("node", "--input-type=module", "-e", "await import("+strconv.Quote("file://"+entry)+"); console.log('IMPORTED')")
	cmd.Env = append(os.Environ(), "PORT="+strconv.Itoa(port))
	// Its own process group, so cleanup also stops a launched binary, which
	// would otherwise keep the test's output open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	done := make(chan bool, 1)
	go func() {
		s := bufio.NewScanner(stdout)
		for s.Scan() {
			if s.Text() == "IMPORTED" {
				done <- true
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("entry import did not finish")
	}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	for i := 0; i < 100; i++ {
		if c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
			c.Close()
			return base
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("server did not listen")
	return ""
}

func get(t *testing.T, url, accept string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header
}

func TestStaticServer(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"dist/index.html": "<h1>home</h1>", "dist/app.js": "console.log(1)", "dist/docs/index.html": "docs",
		"dist/404.html": "missing page", "secret.env": "TOKEN=x"})
	if err := os.Symlink(filepath.Join(dir, "secret.env"), filepath.Join(dir, "dist", "leak")); err != nil {
		t.Fatal(err)
	}
	plan := &Plan{Runtime: "static", StaticDir: "dist", SPA: true, Entry: RuntimeEntry}
	if err := PrepareRuntime(dir, plan); err != nil {
		t.Fatal(err)
	}
	base := startNode(t, dir)
	for _, c := range []struct {
		path, accept string
		status       int
		body, ctype  string
	}{
		{"/", "", 200, "<h1>home</h1>", "text/html"},
		{"/app.js", "", 200, "console.log(1)", "text/javascript"},
		{"/docs/", "", 200, "docs", "text/html"},
		{"/settings/profile", "text/html", 200, "<h1>home</h1>", "text/html"}, // SPA route
		{"/missing.png", "image/png", 404, "missing page", "text/html"},
		{"/../secret.env", "", 404, "missing page", ""},
		{"/%2e%2e/secret.env", "", 404, "missing page", ""},
		{"/leak", "", 404, "missing page", ""}, // symlink out of dist
	} {
		status, body, h := get(t, base+c.path, c.accept)
		if status != c.status || body != c.body || !strings.HasPrefix(h.Get("Content-Type"), c.ctype) {
			t.Errorf("%s: %d %q %s", c.path, status, body, h.Get("Content-Type"))
		}
	}
	resp, err := http.Post(base+"/", "text/plain", strings.NewReader("x"))
	if err != nil || resp.StatusCode != 405 {
		t.Fatalf("POST: %v %v", resp, err)
	}
}

func TestBinaryLauncher(t *testing.T) {
	// A stand-in "binary": a script that starts an HTTP server after a delay,
	// so the launcher must wait for the port before its import finishes.
	dir := writeTree(t, map[string]string{"bin/server": "#!/bin/sh\nsleep 0.5\nexec node -e \"require('http').createServer((q,s)=>s.end('from binary '+process.env.PORT)).listen(+process.env.PORT,'0.0.0.0')\"\n"})
	plan := &Plan{Runtime: "binary", Binary: "bin/server", Entry: RuntimeEntry}
	if err := PrepareRuntime(dir, plan); err != nil {
		t.Fatal(err)
	}
	base := startNode(t, dir)
	port := strings.TrimPrefix(base, "http://127.0.0.1:")
	if status, body, _ := get(t, base+"/", ""); status != 200 || body != "from binary "+port {
		t.Fatalf("binary answered %d %q", status, body)
	}
}

func TestPlanJobs(t *testing.T) {
	plan, err := Detect(writeTree(t, map[string]string{"index.html": "x", "app2it.toml": `
[[jobs]]
name = "report"
schedule = "0 3 * * *"
path = "/jobs/report"
timeout = "5m"

[[jobs]]
name = "sync"
schedule = "@hourly"
path = "/jobs/sync"
`}))
	if err != nil || len(plan.Jobs) != 2 || plan.Jobs[0].TimeoutSeconds != 300 || plan.Jobs[1].TimeoutSeconds != 60 || plan.Jobs[1].Schedule != "@hourly" {
		t.Fatalf("jobs = %+v, %v", plan.Jobs, err)
	}
	for name, spec := range map[string]string{
		"bad name":     `name = "Report!"` + "\nschedule = \"@daily\"\npath = \"/x\"",
		"bad schedule": "name = \"a\"\nschedule = \"every day\"\npath = \"/x\"",
		"relative":     "name = \"a\"\nschedule = \"@daily\"\npath = \"jobs\"",
		"other host":   "name = \"a\"\nschedule = \"@daily\"\npath = \"//evil.test/x\"",
		"long timeout": "name = \"a\"\nschedule = \"@daily\"\npath = \"/x\"\ntimeout = \"1h\"",
	} {
		if _, err := Detect(writeTree(t, map[string]string{"index.html": "x", "app2it.toml": "[[jobs]]\n" + spec + "\n"})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	dup := "[[jobs]]\nname = \"a\"\nschedule = \"@daily\"\npath = \"/x\"\n"
	if _, err := Detect(writeTree(t, map[string]string{"index.html": "x", "app2it.toml": dup + dup})); err == nil {
		t.Error("duplicate job names accepted")
	}
}
