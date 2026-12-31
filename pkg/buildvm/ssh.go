package buildvm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/builder"
	"golang.org/x/crypto/ssh"
)

type Credentials struct {
	ID      string
	Client  ssh.Signer
	Host    ssh.Signer
	hostPEM []byte
}

func newCredentials() (Credentials, error) {
	var c Credentials
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return c, err
	}
	c.ID = hex.EncodeToString(id)
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return c, err
	}
	c.Client, err = ssh.NewSignerFromKey(private)
	if err != nil {
		return c, err
	}
	_, private, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return c, err
	}
	c.Host, err = ssh.NewSignerFromKey(private)
	if err != nil {
		return c, err
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		return c, err
	}
	c.hostPEM = pem.EncodeToMemory(block)
	return c, nil
}

// bootstrap contains only disposable transport keys. Cloud-init completes
// before the readiness marker exists. The caller then disables IMDS before
// sending any tenant material. The AMI must already contain the build agent.
func bootstrap(c Credentials) string {
	host := base64.StdEncoding.EncodeToString(c.hostPEM)
	public := base64.StdEncoding.EncodeToString(ssh.MarshalAuthorizedKey(c.Client.PublicKey()))
	return `#!/bin/sh
set -eu
umask 077
test -x /usr/local/bin/app2it-build-agent
id app2it-build >/dev/null
mkdir -p /home/app2it-build/.ssh
printf '%s' '` + host + `' | base64 -d > /etc/ssh/app2it_build_host_key
printf 'restrict,command="/usr/local/bin/app2it-build-agent" ' > /home/app2it-build/.ssh/authorized_keys
printf '%s' '` + public + `' | base64 -d >> /home/app2it-build/.ssh/authorized_keys
chown -R app2it-build:app2it-build /home/app2it-build/.ssh
cat > /etc/ssh/sshd_config.d/00-app2it-build.conf <<'CONFIG'
HostKey /etc/ssh/app2it_build_host_key
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin no
AllowUsers app2it-build
AllowTcpForwarding no
AllowAgentForwarding no
X11Forwarding no
PermitTunnel no
PermitUserEnvironment no
CONFIG
sshd -t
systemctl restart sshd
touch /run/app2it-build-ready
chmod 644 /run/app2it-build-ready
`
}

type SSHRemote struct{ Port int }

func (r SSHRemote) connect(ctx context.Context, address string, c Credentials) (*ssh.Client, error) {
	port := r.Port
	if port == 0 {
		port = 22
	}
	config := &ssh.ClientConfig{User: "app2it-build", Auth: []ssh.AuthMethod{ssh.PublicKeys(c.Client)}, HostKeyCallback: ssh.FixedHostKey(c.Host.PublicKey())}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	// Deadlines cover the handshake as well as network reads. Closing the
	// connection also unblocks blocked SSH windows when ctx is cancelled.
	if deadline, ok := ctx.Deadline(); ok {
		raw.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	conn, chans, reqs, err := ssh.NewClientConn(raw, raw.RemoteAddr().String(), config)
	if err != nil {
		stop()
		raw.Close()
		return nil, err
	}
	client := ssh.NewClient(conn, chans, reqs)
	// The callback is released when the caller's context ends; callers give
	// connect a child context and cancel it when the session closes.
	return client, nil
}

func (r SSHRemote) Ready(ctx context.Context, address string, c Credentials) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client, err := r.connect(ctx, address, c)
	if err != nil {
		return err
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	var output cappedBuffer
	output.limit = 32
	session.Stdout = &output
	session.Stderr = io.Discard
	if err := session.Run("ready"); err != nil {
		return err
	}
	if strings.TrimSpace(output.String()) != "ready" {
		return errors.New("unexpected build readiness response")
	}
	return nil
}

func (r SSHRemote) Build(ctx context.Context, address string, c Credentials, spec builder.BuildSpec, logs io.Writer, limit int64, proxy string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client, err := r.connect(ctx, address, c)
	if err != nil {
		return fmt.Errorf("connect build VM: %w", err)
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	stage, err := os.MkdirTemp(filepath.Dir(spec.Dir), "vm-output-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	input, writer := io.Pipe()
	defer input.Close()
	output, readerErr := session.StdoutPipe()
	if readerErr != nil {
		return readerErr
	}
	session.Stdin = input
	session.Stderr = &limitedLog{out: logs, remaining: 1 << 20}
	if err := session.Start("build"); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	steps := spec.Steps
	node := builder.AlternateNode(spec.Runtime)
	if node != "" {
		// Also stops an agent from before Job.Node, which would ignore it.
		steps = append([]builder.Step{builder.CheckNodeStep(node)}, steps...)
	}
	job := Job{Steps: steps, Node: node, Env: append([]string{}, spec.Env...), Secrets: spec.Secrets, Timeout: time.Until(deadline), Limit: limit}
	// A project cannot bypass the mandatory proxy by overriding these vars.
	job.Env = append(job.Env, "HTTP_PROXY="+proxy, "HTTPS_PROXY="+proxy, "http_proxy="+proxy, "https_proxy="+proxy, "NO_PROXY=", "no_proxy=", "npm_config_proxy="+proxy, "npm_config_https_proxy="+proxy)
	sent := make(chan error, 1)
	go func() {
		err := json.NewEncoder(writer).Encode(job)
		if err == nil {
			err = WriteArchive(spec.Dir, writer, limit)
		}
		writer.CloseWithError(err)
		sent <- err
	}()
	// Account for the entire stdout stream, including data after tar EOF.
	wire := &io.LimitedReader{R: output, N: limit + int64(MaxFiles)*2048 + 1}
	err = ReadArchive(wire, stage, limit)
	if err == nil {
		_, err = io.Copy(io.Discard, wire)
		if wire.N <= 0 {
			err = errors.New("build output exceeds wire limit")
		}
	}
	if err != nil {
		cancel()
		client.Close()
		input.CloseWithError(err)
	}
	waitErr := session.Wait()
	input.Close() // unblock sender on early guest exit
	sendErr := <-sent
	if err := errors.Join(err, waitErr, sendErr, ctx.Err()); err != nil {
		return fmt.Errorf("remote build: %w", err)
	}
	return ReplaceWorkspace(spec.Dir, stage)
}

func validateProxy(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("EC2 builds require an http proxy URL without credentials")
	}
	ip := net.ParseIP(u.Hostname())
	port, err := strconv.Atoi(u.Port())
	if ip == nil || ip.To4() == nil || !ip.IsPrivate() || err != nil || port < 1 || port > 65535 {
		return errors.New("EC2 proxy must be a private IPv4 address with an explicit port")
	}
	return nil
}

type cappedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("response too large")
	}
	return b.Buffer.Write(p)
}

type limitedLog struct {
	out       io.Writer
	remaining int64
}

func (w *limitedLog) Write(p []byte) (int, error) {
	n := len(p)
	if int64(len(p)) > w.remaining {
		p = p[:w.remaining]
	}
	if len(p) > 0 {
		_, err := w.out.Write(p)
		if err != nil {
			return 0, err
		}
		w.remaining -= int64(len(p))
	}
	return n, nil
}
