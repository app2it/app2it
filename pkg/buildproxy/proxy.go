// Package buildproxy provides the filtering CONNECT proxy used by build VMs.
// It accepts exact registry hostnames only, rejects non-public destinations,
// and dials a validated address directly so DNS cannot change the destination
// between the policy check and the actual connection.
package buildproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Config is installation policy, never taken from a tenant request.
type Config struct {
	AllowedHosts   []string
	DenyCIDRs      []string // VPC/peered CIDRs, including publicly allocated private networks
	MaxTunnels     int
	ConnectTimeout time.Duration
	IdleTimeout    time.Duration
	MaxDuration    time.Duration
	MaxBytes       int64 // each direction of one tunnel
}

// Resolver permits deterministic security tests without querying external DNS.
type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}
type Dialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

type Proxy struct {
	config   Config
	allowed  map[string]bool
	denied   []netip.Prefix
	resolver Resolver
	dialer   Dialer
	slots    chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	active   map[net.Conn]struct{}
	closed   bool
}

// New fails closed on an empty/invalid allow-list. It exposes no wildcard,
// IP-literal, plaintext HTTP, alternate port or arbitrary forwarding mode.
func New(c Config) (*Proxy, error) {
	if c.MaxTunnels == 0 {
		c.MaxTunnels = 128
	}
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = 10 * time.Second
	}
	if c.IdleTimeout == 0 {
		c.IdleTimeout = time.Minute
	}
	if c.MaxDuration == 0 {
		c.MaxDuration = 15 * time.Minute
	}
	if c.MaxBytes == 0 {
		c.MaxBytes = 1 << 30
	}
	if c.MaxTunnels < 1 || c.MaxTunnels > 4096 || c.ConnectTimeout <= 0 || c.IdleTimeout <= 0 || c.MaxDuration <= 0 || c.MaxBytes <= 0 {
		return nil, errors.New("invalid proxy resource limits")
	}
	if len(c.AllowedHosts) == 0 {
		return nil, errors.New("proxy requires an explicit registry hostname allow-list")
	}
	p := &Proxy{config: c, allowed: map[string]bool{}, resolver: net.DefaultResolver, dialer: &net.Dialer{}, slots: make(chan struct{}, c.MaxTunnels), active: map[net.Conn]struct{}{}}
	for _, raw := range c.AllowedHosts {
		host := canonicalHost(raw)
		if !validHost(host) {
			return nil, errors.New("invalid registry hostname in proxy allow-list")
		}
		p.allowed[host] = true
	}
	// Conservative exclusions derived from IANA's IPv4 special-purpose registry.
	// Entire containing ranges are denied even when a few special anycast
	// addresses inside them are globally reachable. Package registries do not
	// need those exceptions. Multicast/reserved and IPv6 are also denied.
	for _, raw := range append([]string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4"}, c.DenyCIDRs...) {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || !prefix.Addr().Is4() {
			return nil, errors.New("proxy deny CIDRs must be valid IPv4 prefixes")
		}
		p.denied = append(p.denied, prefix.Masked())
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	return p, nil
}

func canonicalHost(s string) string { return strings.TrimSuffix(strings.ToLower(s), ".") }
func validHost(s string) bool {
	if len(s) > 253 || net.ParseIP(s) != nil || !strings.Contains(s, ".") {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
func (p *Proxy) permitted(ip netip.Addr) bool {
	// LookupNetIP is explicitly IPv4-only; reject unexpected families instead
	// of allowing mapped IPv4 or translation mechanisms to bypass the policy.
	if !ip.Is4() || !ip.IsGlobalUnicast() {
		return false
	}
	for _, prefix := range p.denied {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
		return
	}
	// Parse the CONNECT authority itself, not a potentially different Host
	// header. No query, URL credentials or encoded hostname is accepted.
	host, port, err := net.SplitHostPort(r.RequestURI)
	host = canonicalHost(host)
	if err != nil || port != "443" || !validHost(host) || !p.allowed[host] || r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
		http.Error(w, "destination denied", http.StatusForbidden)
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		http.Error(w, "proxy busy", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), p.config.MaxDuration)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	connectCtx, stopConnect := context.WithTimeout(ctx, p.config.ConnectTimeout)
	ips, err := p.resolver.LookupNetIP(connectCtx, "ip4", host)
	if err != nil || len(ips) == 0 {
		stopConnect()
		http.Error(w, "destination unavailable", http.StatusBadGateway)
		return
	}
	// Reject mixed public/private responses too, instead of relying on the
	// resolver's address order or trying a private fallback after a dial fails.
	for _, ip := range ips {
		if !p.permitted(ip) {
			stopConnect()
			http.Error(w, "destination denied", http.StatusForbidden)
			return
		}
	}
	var upstream net.Conn
	for _, ip := range ips {
		upstream, err = p.dialer.DialContext(connectCtx, "tcp4", net.JoinHostPort(ip.String(), "443"))
		if err == nil {
			break
		}
	}
	stopConnect()
	if err != nil {
		http.Error(w, "destination unavailable", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "HTTP/1 required", http.StatusHTTPVersionNotSupported)
		return
	}
	client, buffer, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if !p.track(client, upstream) {
		return
	}
	defer p.untrack(client, upstream)
	stopTunnel := context.AfterFunc(ctx, func() { client.Close(); upstream.Close() })
	defer stopTunnel()
	// Clear HTTP server deadlines inherited by the hijacked connection. The
	// tunnel has its own idle and total deadlines, managed below.
	client.SetDeadline(time.Time{})
	if err := client.SetWriteDeadline(time.Now().Add(p.config.IdleTimeout)); err != nil {
		return
	}
	if _, err := buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := buffer.Flush(); err != nil {
		return
	}
	// Preserve any TLS bytes net/http already buffered after the CONNECT
	// headers. Each tunnel is capped in bytes and total/idle wall-clock time.
	done := make(chan struct{}, 2)
	copyDirection := func(dst, src net.Conn, in io.Reader) {
		defer func() { done <- struct{}{} }()
		n, err := io.CopyN(idleWriter{dst, p.config.IdleTimeout}, idleReader{src, in, p.config.IdleTimeout}, p.config.MaxBytes)
		if n == p.config.MaxBytes || err != nil && !errors.Is(err, io.EOF) {
			cancel()
			return
		}
		if half, ok := dst.(interface{ CloseWrite() error }); ok {
			half.CloseWrite()
		} else {
			cancel()
		}
	}
	go copyDirection(upstream, client, buffer.Reader)
	go copyDirection(client, upstream, upstream)
	<-done
	<-done
}

func (p *Proxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		for _, c := range conns {
			c.Close()
		}
		return false
	}
	for _, c := range conns {
		p.active[c] = struct{}{}
	}
	return true
}
func (p *Proxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		delete(p.active, c)
	}
}

// Close cancels pending lookups/dials and closes hijacked tunnels, which
// http.Server.Shutdown does not manage. It is safe to call more than once.
func (p *Proxy) Close() error {
	p.cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for c := range p.active {
		c.Close()
	}
	return nil
}

type idleReader struct {
	conn    net.Conn
	reader  io.Reader
	timeout time.Duration
}

func (r idleReader) Read(b []byte) (int, error) {
	if err := r.conn.SetReadDeadline(time.Now().Add(r.timeout)); err != nil {
		return 0, err
	}
	return r.reader.Read(b)
}

type idleWriter struct {
	conn    net.Conn
	timeout time.Duration
}

func (w idleWriter) Write(b []byte) (int, error) {
	if err := w.conn.SetWriteDeadline(time.Now().Add(w.timeout)); err != nil {
		return 0, err
	}
	return w.conn.Write(b)
}

// Stats returns the number of tunnels and connection attempts currently
// consuming capacity. It never exposes registry credentials or tenant data.
func (p *Proxy) Stats() int { return len(p.slots) }
