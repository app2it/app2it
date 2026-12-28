package buildvm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

const (
	sandboxUser    = "app2it-build"
	sandboxChain   = "APP2IT-BUILD"
	hostLink       = "a2i-host"
	guestLink      = "a2i-build"
	hostAddress    = "10.99.0.1"
	guestAddress   = "10.99.0.2"
	metadataPort   = "169.254.169.254:80"
	ecsCredentials = "169.254.170.2:80"
)

// sandboxPath finds Node in AWS's build images, then the usual tools.
const sandboxPath = "/var/lang/bin:/usr/local/bin:/usr/bin:/bin"

// blockedRanges are destinations a build may never open: the VM's link-local
// services, private networks and non-unicast space.
var blockedRanges = []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4"}

// Sandbox runs commands as an unprivileged user in their own network, which
// reaches public addresses but not the VM, its credentials or private ranges.
// It changes the machine's network settings and is meant for a VM that runs
// one build.
type Sandbox struct {
	Public  string   // must be reachable; default registry.npmjs.org:443
	Blocked []string // must be unreachable, besides the well-known addresses

	ns       netns.NsHandle
	uid, gid int
	home     string
}

// NewSandbox creates the user, network and firewall rules. It needs root and
// the permission to change network settings.
func NewSandbox(ctx context.Context, blocked []string) (*Sandbox, error) {
	s := &Sandbox{Public: "registry.npmjs.org:443", Blocked: blocked, ns: netns.None()}
	if err := s.addUser(ctx); err != nil {
		return nil, fmt.Errorf("create build user: %w", err)
	}
	if err := s.addNetwork(); err != nil {
		return nil, fmt.Errorf("create build network: %w", err)
	}
	if err := addFirewall(ctx); err != nil {
		return nil, fmt.Errorf("restrict build network: %w", err)
	}
	return s, nil
}

func (s *Sandbox) addUser(ctx context.Context) error {
	if err := command(ctx, "useradd", "--create-home", "--shell", "/sbin/nologin", sandboxUser); err != nil {
		return err
	}
	u, err := user.Lookup(sandboxUser)
	if err != nil {
		return err
	}
	if s.uid, err = strconv.Atoi(u.Uid); err != nil {
		return err
	}
	if s.gid, err = strconv.Atoi(u.Gid); err != nil {
		return err
	}
	s.home = u.HomeDir
	work := s.WorkDir()
	if err := os.Mkdir(work, 0o700); err != nil {
		return err
	}
	return os.Chown(work, s.uid, s.gid)
}

// WorkDir is the build user's directory for job files.
func (s *Sandbox) WorkDir() string { return filepath.Join(s.home, "work") }

func (s *Sandbox) addNetwork() error {
	// Namespaces belong to threads. If the original can't be restored, the
	// thread stays locked and Go discards it with the goroutine.
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		orig, err := netns.Get()
		if err != nil {
			errc <- err
			return
		}
		defer orig.Close()
		created, err := netns.New()
		if err != nil {
			errc <- err
			return
		}
		if err := netns.Set(orig); err != nil {
			errc <- err
			return
		}
		s.ns = created
		runtime.UnlockOSThread()
		errc <- nil
	}()
	if err := <-errc; err != nil {
		return err
	}
	if err := netlink.LinkAdd(&netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: hostLink}, PeerName: guestLink}); err != nil {
		return fmt.Errorf("add link: %w", err)
	}
	// The rules below are IPv4 only, so the link must not carry IPv6. Set
	// before the link is up, or it would get a link-local address.
	disable := "/proc/sys/net/ipv6/conf/" + hostLink + "/disable_ipv6"
	if err := os.WriteFile(disable, []byte("1"), 0o644); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	host, err := netlink.LinkByName(hostLink)
	if err != nil {
		return err
	}
	guest, err := netlink.LinkByName(guestLink)
	if err != nil {
		return err
	}
	if err := netlink.LinkSetNsFd(guest, int(s.ns)); err != nil {
		return fmt.Errorf("move link: %w", err)
	}
	if err := configureLink(&netlink.Handle{}, host, hostAddress); err != nil {
		return err
	}
	inside, err := netlink.NewHandleAt(s.ns)
	if err != nil {
		return err
	}
	defer inside.Close()
	loopback, err := inside.LinkByName("lo")
	if err != nil {
		return err
	}
	if err := inside.LinkSetUp(loopback); err != nil {
		return err
	}
	if guest, err = inside.LinkByName(guestLink); err != nil {
		return err
	}
	if err := configureLink(inside, guest, guestAddress); err != nil {
		return err
	}
	if err := inside.RouteAdd(&netlink.Route{LinkIndex: guest.Attrs().Index, Gw: net.ParseIP(hostAddress)}); err != nil {
		return fmt.Errorf("add route: %w", err)
	}
	return os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644)
}

func configureLink(h *netlink.Handle, link netlink.Link, address string) error {
	addr, err := netlink.ParseAddr(address + "/30")
	if err != nil {
		return err
	}
	if err := h.AddrAdd(link, addr); err != nil {
		return fmt.Errorf("add address: %w", err)
	}
	return h.LinkSetUp(link)
}

func addFirewall(ctx context.Context) error {
	resolvers, err := resolverAddresses("/etc/resolv.conf")
	if err != nil {
		return err
	}
	for _, rule := range firewallRules(resolvers) {
		if err := command(ctx, "iptables", append([]string{"-w"}, rule...)...); err != nil {
			return err
		}
	}
	return nil
}

// firewallRules drops everything the build sends to the VM itself (INPUT) or
// through it to a blocked range (FORWARD), except DNS to the VM's resolvers.
// A resolver can be one of the VM's own addresses, so DNS is allowed in both.
func firewallRules(resolvers []string) [][]string {
	rules := [][]string{
		{"-N", sandboxChain},
		{"-t", "nat", "-A", "POSTROUTING", "-s", guestAddress + "/32", "!", "-o", hostLink, "-j", "MASQUERADE"},
	}
	// Inserted in front of existing rules, so the last insert is matched first.
	rules = append(rules, []string{"-I", "INPUT", "-i", hostLink, "-j", "DROP"})
	for _, r := range resolvers {
		for _, proto := range []string{"udp", "tcp"} {
			match := []string{"-d", r + "/32", "-p", proto, "--dport", "53", "-j", "ACCEPT"}
			rules = append(rules, append([]string{"-I", "INPUT", "-i", hostLink}, match...), append([]string{"-A", sandboxChain}, match...))
		}
	}
	for _, r := range blockedRanges {
		rules = append(rules, []string{"-A", sandboxChain, "-d", r, "-j", "DROP"})
	}
	return append(rules, []string{"-A", sandboxChain, "-j", "ACCEPT"},
		[]string{"-I", "FORWARD", "-o", hostLink, "-j", "ACCEPT"},
		[]string{"-I", "FORWARD", "-i", hostLink, "-j", sandboxChain})
}

// resolverAddresses lists the IPv4 resolvers the build's network can use.
// Loopback ones aren't: the build has its own loopback.
func resolverAddresses(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for line := range strings.Lines(string(raw)) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		if ip := net.ParseIP(f[1]).To4(); ip != nil && !ip.IsLoopback() {
			out = append(out, ip.String())
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the build VM has no usable DNS resolver")
	}
	return out, nil
}

// Check proves the isolation from inside the sandbox.
func (s *Sandbox) Check(ctx context.Context) error {
	args := append([]string{"sandbox-check", s.Public, metadataPort, ecsCredentials}, s.Blocked...)
	return s.run(ctx, args, nil, io.Discard, io.Discard)
}

// Run is a SandboxRun: it checks the isolation, then runs the job.
func (s *Sandbox) Run(ctx context.Context, in io.Reader, out, logs io.Writer) error {
	if err := s.Check(ctx); err != nil {
		return err
	}
	return s.run(ctx, []string{"sandbox-build", s.WorkDir()}, in, out, logs)
}

// run starts this program again inside the sandbox. The child reports its
// error on file descriptor 3.
func (s *Sandbox) run(ctx context.Context, args []string, in io.Reader, out, logs io.Writer) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	failure, report, err := os.Pipe()
	if err != nil {
		return err
	}
	defer failure.Close()
	id := strconv.Itoa(s.uid)
	cmd := exec.CommandContext(ctx, "setpriv", append([]string{"--reuid=" + id, "--regid=" + strconv.Itoa(s.gid), "--clear-groups",
		"--no-new-privs", "--bounding-set=-all", "--inh-caps=-all", self}, args...)...)
	// Nothing from the agent's environment: it holds signed addresses.
	cmd.Env = []string{"PATH=" + sandboxPath, "HOME=" + s.home}
	cmd.Dir = s.home
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, logs
	cmd.ExtraFiles = []*os.File{report}
	cmd.WaitDelay = 5 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	err = s.start(cmd)
	report.Close()
	if err != nil {
		return fmt.Errorf("start build: %w", err)
	}
	message := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(failure, maxOutcome))
		message <- string(b)
	}()
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// A tool the build left running can hold the log open after a success.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	// A process the build left behind can't hold the pipe: the child marks it
	// close-on-exec.
	select {
	case m := <-message:
		if m != "" {
			return errors.New(m)
		}
	case <-time.After(5 * time.Second):
	}
	return fmt.Errorf("build stopped: %w", err)
}

// start launches cmd in the sandbox's network. A child inherits the namespace
// of the thread that starts it.
func (s *Sandbox) start(cmd *exec.Cmd) error {
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		orig, err := netns.Get()
		if err != nil {
			errc <- err
			return
		}
		defer orig.Close()
		if err := netns.Set(s.ns); err != nil {
			errc <- err
			return
		}
		err = cmd.Start()
		if netns.Set(orig) == nil {
			runtime.UnlockOSThread()
		}
		errc <- err
	}()
	return <-errc
}

func command(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, clip(out.String()))
	}
	return nil
}

// RunSandboxed is the program inside the sandbox: "sandbox-check" or
// "sandbox-build". It returns the exit code.
func RunSandboxed(ctx context.Context, args []string) int {
	syscall.CloseOnExec(3)
	err := errors.New("unknown sandbox command")
	switch {
	case len(args) >= 2 && args[0] == "sandbox-check":
		err = CheckSandbox(ctx, args[1], args[2:])
	case len(args) == 2 && args[0] == "sandbox-build":
		err = RunAgent(ctx, os.Stdin, os.Stdout, os.Stderr, args[1])
	}
	if err == nil {
		return 0
	}
	_, _ = os.NewFile(3, "report").WriteString(clip(err.Error()))
	return 1
}

// HostedAgent runs one hosted build from the agent's environment.
func HostedAgent(ctx context.Context) error {
	jobURL := os.Getenv("APP2IT_JOB_URL")
	if jobURL == "" {
		return errors.New("APP2IT_JOB_URL is not set")
	}
	return RunHosted(ctx, jobURL, "", os.Stdout, func(ctx context.Context, in io.Reader, out, logs io.Writer) error {
		blocked, err := credentialAddresses(os.Getenv("AWS_CONTAINER_CREDENTIALS_FULL_URI"))
		if err != nil {
			return err
		}
		sandbox, err := NewSandbox(ctx, blocked)
		if err != nil {
			return err
		}
		return sandbox.Run(ctx, in, out, logs)
	})
}
