package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// The skill teaches an AI coding agent to deploy to app2it.
//
//go:embed skill/SKILL.md
var agentSkill string

// skillMark is a line of every version of the skill, so an install replaces
// only its own file.
const skillMark = "name: app2it\n"

// Claude Code reads the first, and Codex the second.
var skillDirs = []string{".claude/skills/app2it", ".agents/skills/app2it"}

func newSkillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Instructions for AI coding agents: install | show",
		Long: `The app2it skill teaches an AI coding agent how to make an app that app2it can
run, check it, deploy it, and read what went wrong. It holds no token.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	var user, force bool
	install := &cobra.Command{
		Use: "install", Short: "Add the skill to this repository, for Claude Code and Codex", Args: cobra.NoArgs,
		Long: `Writes .claude/skills/app2it/SKILL.md and .agents/skills/app2it/SKILL.md at the
top of this repository. Commit them, so that everyone's agent has them. Run it
again after you update the CLI.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			base := gitOutput("rev-parse", "--show-toplevel")
			if user {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				base = home
			} else if base == "" {
				return errors.New("not inside a Git repository; use --user to install it for all your projects")
			}
			return installSkill(cmd.OutOrStdout(), base, force)
		},
	}
	install.Flags().BoolVar(&user, "user", false, "install it in your home folder, for all your projects")
	install.Flags().BoolVar(&force, "force", false, "replace a file that isn't the app2it skill")
	show := &cobra.Command{
		Use: "show", Short: "Print the skill, for an agent that reads another file", Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) { fmt.Fprint(cmd.OutOrStdout(), agentSkill) },
	}
	cmd.AddCommand(install, show)
	return cmd
}

func installSkill(out io.Writer, base string, force bool) error {
	var files []string
	for _, dir := range skillDirs {
		files = append(files, filepath.Join(base, filepath.FromSlash(dir), "SKILL.md"))
	}
	// Look at every file first, so a refusal changes nothing.
	for _, file := range files {
		old, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !force && !strings.Contains(string(old), skillMark) {
			return fmt.Errorf("%s is another skill; use --force to replace it", file)
		}
	}
	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(agentSkill), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "Wrote %s\n", file)
	}
	return nil
}
