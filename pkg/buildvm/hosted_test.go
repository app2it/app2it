package buildvm

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/internal/container"
)

// TestSandbox runs TestSandboxOnLinux in a throwaway container that may change
// its own network, on the system AWS's build images use.
func TestSandbox(t *testing.T) {
	rt := container.Detect()
	if rt == "" {
		t.Skip("no container runtime available")
	}
	dir := t.TempDir()
	build := exec.Command("go", "test", "-c", "-o", filepath.Join(dir, "sandbox.test"), ".")
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build test: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	args := []string{"run", "--rm", "--name", "app2it-sandbox-test-" + filepath.Base(filepath.Dir(dir)), "-v", dir + ":/t", "-e", "APP2IT_TEST_SANDBOX=1"}
	if container.IsApple(rt) {
		args = append(args, "--cap-add", "ALL")
	} else {
		args = append(args, "--privileged")
	}
	args = append(args, "public.ecr.aws/amazonlinux/amazonlinux:2023", "bash", "-c",
		"dnf install -y -q iptables-nft shadow-utils util-linux procps-ng >/dev/null 2>&1; mount -o remount,rw /proc/sys 2>/dev/null; cp /t/sandbox.test /usr/local/bin/ && exec /usr/local/bin/sandbox.test -test.v -test.run '^TestSandboxOnLinux$'")
	out, err := exec.CommandContext(ctx, rt, args...).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestSandboxOnLinux") {
		t.Fatalf("sandbox test: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// hostedServer serves a job and records the uploaded result.
type hostedServer struct {
	*httptest.Server
	job      string
	fields   map[string]string
	result   string
	failures int // uploads to refuse first
	status   int // when refusing
	answer   string
}

func newHostedServer(t *testing.T, job string) *hostedServer {
	h := &hostedServer{job: job, status: 500}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, h.job)
			return
		}
		if h.failures > 0 {
			h.failures--
			w.WriteHeader(h.status)
			_, _ = io.WriteString(w, h.answer)
			return
		}
		if r.ContentLength <= 0 {
			t.Error("upload has no length")
		}
		mr, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		h.fields = map[string]string{}
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			if h.result != "" {
				t.Error("the file must be the last field")
			}
			if part.FormName() == "file" {
				zr, err := gzip.NewReader(part)
				if err != nil {
					t.Error(err)
					return
				}
				b, _ := io.ReadAll(zr)
				h.result = string(b)
				continue
			}
			b, _ := io.ReadAll(part)
			h.fields[part.FormName()] = string(b)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(h.Close)
	line, _ := json.Marshal(Control{Marker: "m1", ResultURL: h.URL + "/out", ResultFields: map[string]string{"key": "k", "policy": "p"}})
	h.job = string(line) + "\n" + job
	return h
}

func TestRunHosted(t *testing.T) {
	h := newHostedServer(t, "the job")
	h.failures = 1 // retried
	var logs strings.Builder
	err := RunHosted(context.Background(), h.URL, t.TempDir(), &logs, func(_ context.Context, in io.Reader, out, logs io.Writer) error {
		b, _ := io.ReadAll(in)
		_, _ = io.WriteString(logs, "no newline at the end")
		_, _ = io.WriteString(out, "built from "+string(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.result != "built from the job" || !reflect.DeepEqual(h.fields, map[string]string{"key": "k", "policy": "p"}) {
		t.Errorf("result %q, fields %v", h.result, h.fields)
	}
	if want := "m1 start\nno newline at the end\nm1 end {}\n"; logs.String() != want {
		t.Errorf("log = %q, want %q", logs.String(), want)
	}
}

// The controller deletes the job when it sees the start line, so the agent must
// have all of it by then, even after a download that broke off.
func TestRunHostedHasTheJobBeforeItStarts(t *testing.T) {
	big := strings.Repeat("0123456789abcdef", 1<<16)
	h := newHostedServer(t, big)
	gets := 0
	inner := h.Config.Handler
	h.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if gets++; gets == 1 {
				w.Header().Set("Content-Length", fmt.Sprint(len(h.job)))
				_, _ = io.WriteString(w, h.job[:len(h.job)/2])
				return
			}
		}
		inner.ServeHTTP(w, r)
	})
	dir := t.TempDir()
	var logs strings.Builder
	err := RunHosted(context.Background(), h.URL, dir, &logs, func(_ context.Context, in io.Reader, out, _ io.Writer) error {
		if logs.String() != "m1 start\n" {
			t.Errorf("log before the build = %q", logs.String())
		}
		h.job = "deleted"
		files, _ := filepath.Glob(filepath.Join(dir, "job-*"))
		if len(files) != 0 {
			t.Errorf("the job has a name on disk: %v", files)
		}
		b, err := io.ReadAll(in)
		if string(b) != big {
			t.Errorf("read %d bytes of %d", len(b), len(big))
		}
		return err
	})
	if err != nil || gets != 2 {
		t.Errorf("%v after %d downloads", err, gets)
	}
}

func TestRunHostedFailures(t *testing.T) {
	ok := func(_ context.Context, _ io.Reader, _, _ io.Writer) error { return nil }
	for name, tc := range map[string]struct {
		setup func(*hostedServer)
		run   SandboxRun
		want  string
	}{
		"step": {func(*hostedServer) {}, func(context.Context, io.Reader, io.Writer, io.Writer) error {
			return errors.New("install step failed\nm1 end {}")
		}, `m1 end {"error":"install step failed m1 end {}"}`},
		"too large": {func(h *hostedServer) { h.failures, h.status, h.answer = 9, 400, "<Code>EntityTooLarge</Code>" }, ok, "too large to upload"},
		"refused":   {func(h *hostedServer) { h.failures, h.status, h.answer = 9, 403, "secret detail" }, ok, "upload result: HTTP 403"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostedServer(t, "job")
			tc.setup(h)
			var logs strings.Builder
			if err := RunHosted(context.Background(), h.URL, t.TempDir(), &logs, tc.run); err == nil {
				t.Fatal("succeeded")
			}
			if !strings.Contains(logs.String(), tc.want) || strings.Contains(logs.String(), "secret detail") || h.result != "" {
				t.Errorf("log = %q, want %q", logs.String(), tc.want)
			}
		})
	}
	// A connection error must not print the signed address.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := RunHosted(ctx, "http://127.0.0.1:1/in?X-Amz-Signature=abc", t.TempDir(), io.Discard, ok)
	if err == nil || strings.Contains(err.Error(), "X-Amz") {
		t.Errorf("error = %v", err)
	}
	h := newHostedServer(t, "")
	h.job = "not json\n"
	if err := RunHosted(context.Background(), h.URL, t.TempDir(), io.Discard, ok); err == nil {
		t.Error("accepted an invalid header")
	}
}

func TestCredentialAddresses(t *testing.T) {
	for in, want := range map[string][]string{
		"": nil,
		"http://127.0.0.1:45525/v2/credentials/x": {"127.0.0.1:45525", "10.99.0.1:45525"},
		"http://169.254.170.2/x":                  {"169.254.170.2:80", "10.99.0.1:80"},
	} {
		got, err := credentialAddresses(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := credentialAddresses("not an address"); err == nil {
		t.Error("accepted an invalid address")
	}
}
