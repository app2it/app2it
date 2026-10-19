// build-proxy runs separately from the controller and tenant build VMs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/appit-platform/appit/internal/version"
	"github.com/appit-platform/appit/pkg/buildproxy"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.String())
		return
	}
	listen := flag.String("listen", "127.0.0.1:3128", "private HTTP/1 CONNECT listener")
	hosts := flag.String("allow-hosts", os.Getenv("BUILD_PROXY_ALLOWED_HOSTS"), "comma-separated exact registry hostnames (required)")
	deny := flag.String("deny-cidrs", os.Getenv("BUILD_PROXY_DENY_CIDRS"), "additional IPv4 ranges to block, including the installation VPC")
	flag.Parse()
	split := func(raw string) []string {
		if raw == "" {
			return nil
		}
		values := strings.Split(raw, ",")
		for i := range values {
			values[i] = strings.TrimSpace(values[i])
		}
		return values
	}
	proxy, err := buildproxy.New(buildproxy.Config{AllowedHosts: split(*hosts), DenyCIDRs: split(*deny)})
	if err != nil {
		log.Fatal(err)
	}
	defer proxy.Close()
	server := &http.Server{Addr: *listen, Handler: proxy, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	log.Printf("[build-proxy] appit %s listening on %s; %d allowed registry hosts", version.String(), *listen, len(split(*hosts)))
	if err := serve(ctx, server, proxy); err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, server *http.Server, proxy *buildproxy.Proxy) error {
	defer proxy.Close()
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
	// net/http does not close hijacked CONNECT tunnels on Shutdown.
	proxy.Close()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(shutdown)
}
