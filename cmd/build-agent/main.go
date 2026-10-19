// build-agent is baked into an arm64 build AMI, never run on the control plane.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/appit-platform/appit/internal/version"
	"github.com/appit-platform/appit/pkg/buildvm"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.String())
		return
	}
	// Ignore the SSH client's environment and use only baked runtime locations.
	os.Setenv("PATH", "/usr/local/bin:/usr/bin:/bin")
	if _, err := os.Stat("/run/appit-build-ready"); err != nil {
		os.Exit(1)
	}
	switch os.Getenv("SSH_ORIGINAL_COMMAND") {
	case "ready":
		fmt.Println("ready")
		return
	case "build":
	default:
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := buildvm.RunAgent(ctx, os.Stdin, os.Stdout, os.Stderr, "/home/appit-build/work"); err != nil {
		fmt.Fprintln(os.Stderr, "build agent:", err)
		os.Exit(1)
	}
}
