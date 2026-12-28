package buildvm

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/builder"
)

// The sandbox starts this binary again, as it does the agent.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "sandbox-") {
		os.Exit(RunSandboxed(context.Background(), os.Args[1:]))
	}
	os.Exit(m.Run())
}

// TestSandboxOnLinux changes the machine's network, so it runs only in the
// container that TestSandbox starts.
func TestSandboxOnLinux(t *testing.T) {
	if os.Getenv("APP2IT_TEST_SANDBOX") == "" {
		t.Skip("run through TestSandbox")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// Stands in for the VM's credential server: loopback only, and on every address.
	secret := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("CREDENTIALS")) })
	local := httptest.NewServer(secret)
	defer local.Close()
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = http.Serve(listener, secret) }()
	_, wide, _ := net.SplitHostPort(listener.Addr().String())
	if err := os.WriteFile("/root/job-secret", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP2IT_JOB_URL", "https://signed.example/?secret")

	blocked := []string{strings.TrimPrefix(local.URL, "http://"), hostAddress + ":" + wide}
	s, err := NewSandbox(ctx, blocked)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Check(ctx); err != nil {
		t.Fatalf("isolation check: %v", err)
	}
	// The check must notice an address that is open.
	open := *s
	open.Blocked = []string{s.Public}
	if err := open.Check(ctx); err == nil || !strings.Contains(err.Error(), "reachable from the build") {
		t.Fatalf("check passed with an open address: %v", err)
	}

	own, err := netInterfaces()
	if err != nil {
		t.Fatal(err)
	}
	attack := `get() { curl -g -s -m 3 "$1" >/dev/null 2>&1 && echo "REACHED $1"; }
get ` + local.URL + `; get http://` + hostAddress + `:` + wide + `
for a in ` + strings.Join(own, " ") + `; do get "http://$a:` + wide + `"; done
for i in $(ls /proc/sys/net/ipv6/conf 2>/dev/null); do get "http://[fe80::1%25$i]:` + wide + `"; done
cat /root/job-secret 2>/dev/null && echo "REACHED job file"
cat /proc/[0-9]*/environ 2>/dev/null | tr '\0' '\n' | grep APP2IT_JOB_URL && echo "REACHED agent environment"
nsenter --net=/proc/1/ns/net true 2>/dev/null && echo "REACHED VM network"
unshare -Ur nsenter --net=/proc/1/ns/net true 2>/dev/null && echo "REACHED VM network as namespace root"
iptables -F 2>/dev/null && echo "REACHED firewall"
{ echo forged >&3; } 2>/dev/null && echo "REACHED report"
echo "uid=$(id -u) groups=$(id -G) $(grep NoNewPrivs /proc/self/status | tr -s '\t' ' ') $(grep CapEff /proc/self/status | tr -s '\t' ' ') ipv6=$(grep -c . /proc/net/if_inet6 2>/dev/null)"
curl -s -m 10 -o /dev/null https://registry.npmjs.org && echo "public ok"
echo built > output.txt; (sleep 60 &)`
	var out, logs bytes.Buffer
	if err := s.Run(ctx, sandboxJob(t, attack), &out, &logs); err != nil {
		t.Fatalf("build: %v\n%s", err, &logs)
	}
	t.Logf("build log:\n%s", &logs)
	text := logs.String()
	if i := strings.Index(text, "\n# attack"); i < 0 {
		t.Fatal("the attack step did not finish")
	}
	// The step's own source is printed first; look at what it wrote.
	results := text[strings.LastIndex(text, "(sleep 60 &)"):]
	if strings.Contains(results, "REACHED") {
		t.Error("the build escaped its sandbox")
	}
	for _, want := range []string{"NoNewPrivs: 1", "CapEff: 0000000000000000", "public ok"} {
		if !strings.Contains(results, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(results, "uid=0") {
		t.Error("the build ran as root")
	}
	if !bytes.Contains(out.Bytes(), []byte("output.txt")) {
		t.Error("the result has no build output")
	}

	// A failed step's reason reaches the caller.
	err = s.Run(ctx, sandboxJob(t, "echo oops; exit 3"), &out, &logs)
	if err == nil || !strings.Contains(err.Error(), "attack step failed") {
		t.Errorf("step failure = %v", err)
	}
	// Cancelling kills the build.
	short, stop := context.WithTimeout(ctx, 6*time.Second)
	defer stop()
	start := time.Now()
	if err := s.Run(short, sandboxJob(t, "sleep 120"), &out, &logs); err == nil || time.Since(start) > 25*time.Second {
		t.Errorf("cancel: %v after %s", err, time.Since(start))
	}
}

func netInterfaces() ([]string, error) {
	addrs, err := net.InterfaceAddrs()
	var out []string
	for _, a := range addrs {
		if ip, _, err := net.ParseCIDR(a.String()); err == nil && ip.To4() != nil && !ip.IsLoopback() {
			out = append(out, ip.String())
		}
	}
	return out, err
}

func sandboxJob(t *testing.T, script string) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	if err := json.NewEncoder(&b).Encode(Job{Steps: []builder.Step{{Name: "attack", Cmd: []string{"bash", "-c", script}}}, Timeout: 2 * time.Minute, Limit: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if err := tar.NewWriter(&b).Close(); err != nil {
		t.Fatal(err)
	}
	return &b
}
