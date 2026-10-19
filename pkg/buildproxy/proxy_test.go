package buildproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lookupFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f lookupFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

type dialFunc func(context.Context, string, string) (net.Conn, error)

func (f dialFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}
func newTestProxy(t *testing.T, c Config) *Proxy {
	t.Helper()
	if c.AllowedHosts == nil {
		c.AllowedHosts = []string{"registry.npmjs.org"}
	}
	p, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}
func request(authority string) *http.Request {
	return &http.Request{Method: http.MethodConnect, RequestURI: authority, Header: make(http.Header)}
}
func responseStatus(t *testing.T, p *Proxy, authority string) int {
	t.Helper()
	w := httptest.NewRecorder()
	p.ServeHTTP(w, request(authority))
	return w.Code
}

func TestForbiddenAuthoritiesNeverResolve(t *testing.T) {
	p := newTestProxy(t, Config{})
	p.resolver = lookupFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("DNS lookup for forbidden authority")
		return nil, errors.New("forbidden")
	})
	for _, authority := range []string{"evil.example:443", "registry.npmjs.org.evil.example:443", "registry.npmjs.org:80", "registry.npmjs.org:0443", "registry.npmjs.org", "user@registry.npmjs.org:443", "127.0.0.1:443", "[::1]:443", "registry.npmjs.org%00.evil:443", "registry.npmjs.org:443/path", "https://registry.npmjs.org:443"} {
		t.Run(authority, func(t *testing.T) {
			if status := responseStatus(t, p, authority); status != 403 {
				t.Fatalf("status %d", status)
			}
		})
	}
	r := request("registry.npmjs.org:443")
	r.Method = "GET"
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	if w.Code != 405 {
		t.Fatal("accepted non-CONNECT")
	}
	r = request("registry.npmjs.org:443")
	r.ContentLength = 10
	w = httptest.NewRecorder()
	p.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("accepted CONNECT body")
	}
}

func TestSpecialAddressesAndMixedDNSAreDenied(t *testing.T) {
	for _, address := range []string{"0.1.2.3", "10.0.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.31.1.1", "192.0.0.9", "192.0.2.1", "192.88.99.1", "192.168.0.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255", "::1", "fd00::1", "::ffff:10.0.0.1", "8.8.4.4"} {
		t.Run(address, func(t *testing.T) {
			p := newTestProxy(t, Config{DenyCIDRs: []string{"8.8.4.0/24"}})
			p.resolver = lookupFunc(func(_ context.Context, network, host string) ([]netip.Addr, error) {
				if network != "ip4" {
					t.Error("resolver not IPv4-only")
				}
				return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr(address)}, nil
			})
			p.dialer = dialFunc(func(context.Context, string, string) (net.Conn, error) {
				t.Error("dialed forbidden DNS response")
				return nil, errors.New("forbidden")
			})
			if status := responseStatus(t, p, "registry.npmjs.org:443"); status != 403 {
				t.Fatalf("status %d", status)
			}
		})
	}
}

func TestConfigurationFailsClosed(t *testing.T) {
	for _, c := range []Config{{}, {AllowedHosts: []string{"*"}}, {AllowedHosts: []string{"*.npmjs.org"}}, {AllowedHosts: []string{"127.0.0.1"}}, {AllowedHosts: []string{"registry.npmjs.org"}, DenyCIDRs: []string{"bad"}}, {AllowedHosts: []string{"registry.npmjs.org"}, DenyCIDRs: []string{"::/0"}}, {AllowedHosts: []string{"registry.npmjs.org"}, MaxTunnels: -1}} {
		if _, err := New(c); err == nil {
			t.Fatalf("accepted invalid config: %+v", c)
		}
	}
}

// A real HTTP server exercises CONNECT hijacking and buffered tunnel bytes.
// Only the substituted upstream dialer uses a pipe; no external DNS/network.
func openTunnel(t *testing.T, server *httptest.Server, payload string) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "CONNECT registry.npmjs.org:443 HTTP/1.1\r\nHost: ignored.example\r\n\r\n%s", payload)
	reader := bufio.NewReader(conn)
	res, err := http.ReadResponse(reader, request("registry.npmjs.org:443"))
	if err != nil {
		t.Fatal(err)
	}
	return conn, reader, res.StatusCode
}

func TestPinnedDialAndBufferedTunnelBytes(t *testing.T) {
	p := newTestProxy(t, Config{})
	var lookups atomic.Int32
	p.resolver = lookupFunc(func(_ context.Context, network, host string) ([]netip.Addr, error) {
		lookups.Add(1)
		if host != "registry.npmjs.org" {
			t.Errorf("host %s", host)
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})
	p.dialer = dialFunc(func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp4" || addr != "8.8.8.8:443" {
			t.Errorf("unpinned dial %s %s", network, addr)
		}
		client, upstream := net.Pipe()
		go func() {
			defer upstream.Close()
			b := make([]byte, 4)
			if _, err := io.ReadFull(upstream, b); err == nil {
				upstream.Write(b)
			}
		}()
		return client, nil
	})
	server := httptest.NewServer(p)
	defer server.Close()
	conn, reader, status := openTunnel(t, server, "ping")
	defer conn.Close()
	if status != 200 {
		t.Fatalf("CONNECT %d", status)
	}
	b := make([]byte, 4)
	if _, err := io.ReadFull(reader, b); err != nil {
		t.Fatal(err)
	}
	if string(b) != "ping" {
		t.Fatalf("payload %q", b)
	}
	if lookups.Load() != 1 {
		t.Fatal("destination was resolved again during dial")
	}
}

func TestCapacityAndShutdownCloseHijackedConnections(t *testing.T) {
	p := newTestProxy(t, Config{MaxTunnels: 1})
	p.resolver = lookupFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})
	p.dialer = dialFunc(func(context.Context, string, string) (net.Conn, error) {
		client, upstream := net.Pipe()
		t.Cleanup(func() { upstream.Close() })
		return client, nil
	})
	server := httptest.NewServer(p)
	defer server.Close()
	_, reader, status := openTunnel(t, server, "")
	if status != 200 {
		t.Fatalf("CONNECT %d", status)
	}
	if status := responseStatus(t, p, "registry.npmjs.org:443"); status != 503 {
		t.Fatalf("capacity response %d", status)
	}
	p.Close()
	if _, err := reader.ReadByte(); err == nil {
		t.Fatal("shutdown left tunnel open")
	}
	deadline := time.Now().Add(time.Second)
	for p.Stats() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if p.Stats() != 0 {
		t.Fatal("tunnel capacity not released")
	}
}

func TestConnectTimeoutAndClosedProxy(t *testing.T) {
	p := newTestProxy(t, Config{ConnectTimeout: 20 * time.Millisecond})
	p.resolver = lookupFunc(func(ctx context.Context, _, _ string) ([]netip.Addr, error) { <-ctx.Done(); return nil, ctx.Err() })
	if status := responseStatus(t, p, "registry.npmjs.org:443"); status != 502 {
		t.Fatalf("timeout response %d", status)
	}
	p.Close()
	if status := responseStatus(t, p, "registry.npmjs.org:443"); status != 502 {
		t.Fatalf("closed response %d", status)
	}
}

func TestConcurrentTunnelsRace(t *testing.T) {
	p := newTestProxy(t, Config{MaxTunnels: 8})
	p.resolver = lookupFunc(func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("no DNS") })
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			p.ServeHTTP(w, request("registry.npmjs.org:443"))
		}()
	}
	wg.Wait()
	if p.Stats() != 0 {
		t.Fatal("capacity leaked")
	}
}

func TestIdleAndLifetimeLimitsCloseTunnel(t *testing.T) {
	for _, limit := range []string{"idle", "lifetime"} {
		t.Run(limit, func(t *testing.T) {
			c := Config{IdleTimeout: time.Second, MaxDuration: time.Second}
			if limit == "idle" {
				c.IdleTimeout = 20 * time.Millisecond
			} else {
				c.MaxDuration = 20 * time.Millisecond
			}
			p := newTestProxy(t, c)
			p.resolver = lookupFunc(func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
			})
			p.dialer = dialFunc(func(context.Context, string, string) (net.Conn, error) {
				client, upstream := net.Pipe()
				t.Cleanup(func() { upstream.Close() })
				return client, nil
			})
			server := httptest.NewServer(p)
			defer server.Close()
			_, reader, status := openTunnel(t, server, "")
			if status != 200 {
				t.Fatalf("CONNECT %d", status)
			}
			start := time.Now()
			if _, err := reader.ReadByte(); err == nil {
				t.Fatal("stalled tunnel left open")
			}
			if time.Since(start) > 500*time.Millisecond {
				t.Fatal("limit did not close stalled tunnel")
			}
		})
	}
}

func TestTunnelByteLimit(t *testing.T) {
	p := newTestProxy(t, Config{MaxBytes: 8})
	p.resolver = lookupFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})
	received := make(chan int, 1)
	p.dialer = dialFunc(func(context.Context, string, string) (net.Conn, error) {
		client, upstream := net.Pipe()
		go func() { defer upstream.Close(); b, _ := io.ReadAll(upstream); received <- len(b) }()
		return client, nil
	})
	server := httptest.NewServer(p)
	defer server.Close()
	_, reader, status := openTunnel(t, server, "0123456789abcdef")
	if status != 200 {
		t.Fatalf("CONNECT %d", status)
	}
	if _, err := reader.ReadByte(); err == nil {
		t.Fatal("limit left tunnel open")
	}
	select {
	case n := <-received:
		if n != 8 {
			t.Fatalf("forwarded %d bytes, want 8", n)
		}
	case <-time.After(time.Second):
		t.Fatal("upstream connection leaked")
	}
}

func TestHTTPSClientThroughProxy(t *testing.T) {
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/package.tgz" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		io.WriteString(w, "registry-tarball")
	}))
	defer backend.Close()
	cert := backend.Certificate()
	if len(cert.DNSNames) == 0 {
		t.Fatal("TLS fixture has no DNS name")
	}
	host := cert.DNSNames[0]
	p := newTestProxy(t, Config{AllowedHosts: []string{host}})
	p.resolver = lookupFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})
	p.dialer = dialFunc(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", backend.Listener.Addr().String())
	})
	server := httptest.NewServer(p)
	defer server.Close()
	proxyURL, _ := url.Parse(server.URL)
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second}
	response, err := client.Get("https://" + host + "/package.tgz")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 200 || string(body) != "registry-tarball" {
		t.Fatalf("registry response %d %q: %v", response.StatusCode, body, err)
	}
}
