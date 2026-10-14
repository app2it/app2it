package main

import (
	"fmt"
	"os"
)

const version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		printHelp()
		os.Exit(0)
	}

	command := os.Args[1]

	switch command {
	case "version", "--version", "-v":
		fmt.Printf("appit CLI version %s\n", version)
	case "init":
		fmt.Println("Initializing appit project in current directory...")
		// Will wire to control plane in Phase 2/8
	case "deploy":
		if err := runDeploy(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "appit deploy: %v\n", err)
			os.Exit(1)
		}
	case "logs":
		fmt.Println("Streaming real-time logs...")
		// Will wire in Phase 7
	case "db":
		fmt.Println("Managing Aurora database resources...")
		// Will wire in Phase 5
	case "help", "--help", "-h":
		printHelp()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", command)
		printHelp()
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Printf(`appit — Serverless PaaS on AWS Lambda Web Functions (v%s)

Usage:
  appit <command> [options]

Available Commands:
  init        Initialize current directory as an appit project and configure git remote
  deploy      Deploy a pushed branch or commit (use a commit SHA to roll back)
  logs        Stream real-time build and application logs (-f to follow)
  db          Inspect or manage provisioned Aurora Serverless v2 database
  version     Show appit CLI version
  help        Help about any command

`, version)
}
