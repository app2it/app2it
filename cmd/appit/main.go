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
		exitOnError("init", runInit(os.Args[2:]))
	case "git-credential":
		exitOnError("git-credential", runGitCredential(os.Args[2:]))
	case "deploy":
		exitOnError("deploy", runDeploy(os.Args[2:]))
	case "login":
		exitOnError("login", runLogin(os.Args[2:]))
	case "admin":
		exitOnError("admin", runAdmin(os.Args[2:]))
	case "deployments":
		exitOnError("deployments", runDeployments(os.Args[2:]))
	case "logs":
		exitOnError("logs", runLogs(os.Args[2:]))
	case "env":
		exitOnError("env", runEnv(os.Args[2:]))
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

func exitOnError(command string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "appit %s: %v\n", command, err)
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Printf(`appit — Serverless PaaS on AWS Lambda Web Functions (v%s)

Usage:
  appit <command> [options]

Available Commands:
  login       Save an API token for this machine (--token, or paste when prompted)
  init        Create a project for this git repository and add the "appit" git remote
  deploy      Deploy a pushed branch or commit (use a commit SHA to roll back)
  deployments List recent deployments and their status
  logs        Show a deployment's build log: logs <deployment-id>
  env         Manage environment variables: env list | set [--secret] KEY=VALUE... | unset KEY...
  db          Inspect or manage provisioned Aurora Serverless v2 database
  admin       Admin tasks: create-user --email <email> [--name] [--admin]
  version     Show appit CLI version
  help        Help about any command

`, version)
}
