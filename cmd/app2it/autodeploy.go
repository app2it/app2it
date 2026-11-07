package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

func newAutoDeployCmd() *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "auto-deploy [on|off]",
		Short: "Show or set whether pushing the default branch deploys it",
		Long: `With auto-deploy on (the default), pushing the default branch deploys it.
With it off, pushes only store code; deploy explicitly with "app2it deploy <sha>".`,
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"on", "off"},
		RunE: func(_ *cobra.Command, args []string) error {
			setting := ""
			if len(args) == 1 {
				setting = args[0]
			}
			return runAutoDeploy(project, setting)
		},
	}
	addProjectFlag(cmd, &project)
	return cmd
}

func runAutoDeploy(project, setting string) error {
	if setting != "" && setting != "on" && setting != "off" {
		return fmt.Errorf("expected on or off, not %q", setting)
	}
	slug, err := resolveProject(project)
	if err != nil {
		return err
	}
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	manual := false
	if setting == "" {
		info, err := api.GetProject(ctx, slug)
		if err != nil {
			return err
		}
		manual = info.ManualDeploy
	} else {
		p, err := api.SetManualDeploy(ctx, slug, setting == "off")
		if err != nil {
			return err
		}
		manual = p.ManualDeploy
	}
	if manual {
		fmt.Printf("Auto-deploy is off for %s: pushes store code; deploy with `app2it deploy <sha>`.\n", slug)
	} else {
		fmt.Printf("Auto-deploy is on for %s: pushing the default branch deploys it.\n", slug)
	}
	return nil
}
