package buildvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/builder"
	"golang.org/x/crypto/ssh"
)

func testSSH(t *testing.T, c Credentials, serve func(context.Context, io.Reader, io.Writer, io.Writer) error) SSHRemote {
	t.Helper()
	config := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(key.Marshal(), c.Client.PublicKey().Marshal()) {
			return nil, errors.New("wrong client")
		}
		return nil, nil
	}}
	config.AddHostKey(c.Host)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer raw.Close()
				stop := context.AfterFunc(ctx, func() { raw.Close() })
				defer stop()
				conn, channels, requests, err := ssh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				for next := range channels {
					if next.ChannelType() != "session" {
						next.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					ch, reqs, err := next.Accept()
					if err != nil {
						return
					}
					for req := range reqs {
						if req.Type != "exec" {
							req.Reply(false, nil)
							continue
						}
						var payload struct{ Command string }
						ssh.Unmarshal(req.Payload, &payload)
						req.Reply(true, nil)
						var runErr error
						if payload.Command == "ready" {
							io.WriteString(ch, "ready\n")
						} else {
							runErr = serve(ctx, ch, ch, ch.Stderr())
						}
						status := uint32(0)
						if runErr != nil {
							status = 1
							io.WriteString(ch.Stderr(), "build failed\n")
						}
						ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
						ch.Close()
						break
					}
				}
			}()
		}
	}()
	t.Cleanup(func() { cancel(); listener.Close(); wg.Wait() })
	return SSHRemote{Port: listener.Addr().(*net.TCPAddr).Port}
}

func TestSSHBuildRoundTrip(t *testing.T) {
	c, err := newCredentials()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	remote := testSSH(t, c, func(ctx context.Context, in io.Reader, out, logs io.Writer) error {
		return RunAgent(ctx, in, out, logs, work)
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "input.txt"), []byte("source"), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := remote.Ready(ctx, "127.0.0.1", c); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	spec := builder.BuildSpec{Dir: dir, Env: []string{"VALUE=secret over SSH", "HTTPS_PROXY=http://evil.invalid"}, Steps: []builder.Step{{Name: "build", Cmd: []string{"sh", "-c", `test "$HTTPS_PROXY" = http://10.0.1.5:3128 && test -z "$NO_PROXY" && cat input.txt > output.txt && printf '%s' "$VALUE" >> output.txt && echo 'build log' && ln -s output.txt output-link`}}}}
	if err := remote.Build(ctx, "127.0.0.1", c, spec, &logs, 1<<20, "http://10.0.1.5:3128"); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "output-link"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "sourcesecret over SSH" || !strings.Contains(logs.String(), "build log") {
		t.Fatalf("content %q logs %q", content, logs.String())
	}
	if strings.Contains(logs.String(), "secret over SSH") {
		t.Fatal("environment leaked into logs")
	}
	if _, err := os.Stat(filepath.Join(dir, ".app2it-home")); !os.IsNotExist(err) {
		t.Fatal("agent home included in output")
	}
}
func TestSSHRejectsWrongHostKey(t *testing.T) {
	c, _ := newCredentials()
	remote := testSSH(t, c, func(context.Context, io.Reader, io.Writer, io.Writer) error { return nil })
	other, _ := newCredentials()
	c.Host = other.Host
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := remote.Ready(ctx, "127.0.0.1", c); err == nil {
		t.Fatal("accepted wrong host key")
	}
}
func TestSSHFailedBuildPreservesSource(t *testing.T) {
	c, _ := newCredentials()
	remote := testSSH(t, c, func(ctx context.Context, in io.Reader, out, logs io.Writer) error { return errors.New("crash") })
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "source"), []byte("unchanged"), 0600)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := remote.Build(ctx, "127.0.0.1", c, builder.BuildSpec{Dir: dir}, io.Discard, 1024, "http://10.0.1.5:3128"); err == nil {
		t.Fatal("accepted crashed build")
	}
	b, err := os.ReadFile(filepath.Join(dir, "source"))
	if err != nil || string(b) != "unchanged" {
		t.Fatal("source replaced on failure")
	}
}
func TestAgentRejectsLimitsAndEmptyCommand(t *testing.T) {
	for i, job := range []Job{{Timeout: time.Second, Limit: 0}, {Timeout: time.Hour * 2, Limit: 10}, {Timeout: time.Second, Limit: 10, Steps: []builder.Step{{Cmd: nil}}}} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			var in bytes.Buffer
			json.NewEncoder(&in).Encode(job)
			if err := RunAgent(context.Background(), &in, io.Discard, io.Discard, t.TempDir()); err == nil {
				t.Fatal("accepted invalid job")
			}
		})
	}
}

func TestSSHBuildDeadlineUnblocksTransfer(t *testing.T) {
	c, _ := newCredentials()
	remote := testSSH(t, c, func(ctx context.Context, in io.Reader, out, logs io.Writer) error {
		// Consume input, then simulate a guest that stalls before returning output.
		_, err := io.Copy(io.Discard, in)
		if err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := remote.Build(ctx, "127.0.0.1", c, builder.BuildSpec{Dir: dir}, io.Discard, 1024, "http://10.0.1.5:3128"); err == nil {
		t.Fatal("accepted stalled guest")
	}
	if time.Since(start) > time.Second {
		t.Fatal("deadline did not unblock SSH transfer")
	}
}

// A project on another Node version builds with it when the image has it, and
// fails clearly when it doesn't, instead of building with the default.
func TestSSHBuildUsesTheRuntimesNode(t *testing.T) {
	t.Setenv("PATH", os.Getenv("PATH")) // restored after the agent changes it
	previous := nodeRoot
	t.Cleanup(func() { nodeRoot = previous })
	build := func() (string, error) {
		c, err := newCredentials()
		if err != nil {
			t.Fatal(err)
		}
		work := t.TempDir()
		remote := testSSH(t, c, func(ctx context.Context, in io.Reader, out, logs io.Writer) error {
			return RunAgent(ctx, in, out, logs, work)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var logs bytes.Buffer
		spec := builder.BuildSpec{Dir: t.TempDir(), Runtime: "nodejs26.x", Steps: []builder.Step{{Name: "build", Cmd: []string{"sh", "-c", "node --which"}}}}
		err = remote.Build(ctx, "127.0.0.1", c, spec, &logs, 1<<20, "http://10.0.1.5:3128")
		return logs.String(), err
	}

	nodeRoot = t.TempDir()
	// Whatever Node this machine has, make the default one report 24.
	fake := func(dir, major string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nif [ \"$1\" = --which ]; then echo building-with-" + major + "; exit 0; fi\n[ \"$3\" = " + major + " ] || { echo \"no Node $3\" >&2; exit 1; }\n"
		if err := os.WriteFile(filepath.Join(dir, "node"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	defaults := t.TempDir()
	fake(defaults, "24")
	t.Setenv("PATH", defaults+":"+os.Getenv("PATH"))
	if logs, err := build(); err == nil || !strings.Contains(logs, "no Node 26") || strings.Contains(logs, "building-with") {
		t.Fatalf("image without Node 26: err = %v\n%s", err, logs)
	}
	t.Setenv("PATH", defaults+":"+os.Getenv("PATH"))
	fake(filepath.Join(nodeRoot, "node26", "bin"), "26")
	if logs, err := build(); err != nil || !strings.Contains(logs, "building-with-26") {
		t.Fatalf("image with Node 26: err = %v\n%s", err, logs)
	}
}
