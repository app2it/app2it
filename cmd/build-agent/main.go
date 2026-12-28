// build-agent runs one build inside a disposable VM, never on the control
// plane: baked into the EC2 build image (started over SSH), or downloaded by a
// CodeBuild VM ("hosted").
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/app2it/app2it/internal/version"
	"github.com/app2it/app2it/pkg/buildvm"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version.String())
		return
	}
	if len(os.Args) > 1 {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		if os.Args[1] != "hosted" {
			os.Exit(buildvm.RunSandboxed(ctx, os.Args[1:]))
		}
		if err := buildvm.HostedAgent(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "build agent:", err)
			os.Exit(1)
		}
		return
	}
	// Ignore the SSH client's environment and use only baked runtime locations.
	os.Setenv("PATH", "/usr/local/bin:/usr/bin:/bin")
	if _, err := os.Stat("/run/app2it-build-ready"); err != nil {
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
	if err := buildvm.RunAgent(ctx, os.Stdin, os.Stdout, os.Stderr, "/home/app2it-build/work"); err != nil {
		fmt.Fprintln(os.Stderr, "build agent:", err)
		os.Exit(1)
	}
}
