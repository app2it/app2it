package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/models"
)

func newChecksCmd() *cobra.Command {
	var project string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "checks",
		Short: "Show serious problems found in the live app's packages",
		Long: `Every day app2it compares the packages of the live app with new data about known
vulnerabilities and malicious packages. This shows the newest result. It never
stops the app: update the packages and deploy again.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			slug, api, err := jobsAPI(project)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			v, err := api.LiveCheck(ctx, slug)
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(v)
			}
			return printLiveCheck(slug, v)
		},
	}
	addProjectFlag(cmd, &project)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func printLiveCheck(slug string, v *models.LiveCheckView) error {
	switch v.Status {
	case models.LiveCheckOff:
		fmt.Println("This app2it installation doesn't check packages.")
		return nil
	case models.LiveCheckNotLive:
		fmt.Printf("%s has no live app to check.\n", slug)
		return nil
	case models.LiveCheckWaiting:
		fmt.Printf("The packages of %s's live version haven't been checked yet.\n", slug)
	case models.CheckNotRun:
		fmt.Printf("The packages of %s can't be checked.\n", slug)
	case models.CheckPassed:
		fmt.Printf("No serious problems in the packages of %s. Checked %s.\n", slug, ago(*v.CheckedAt))
	default:
		fmt.Printf("The live version of %s has packages with serious problems. Checked %s.\n\n", slug, ago(*v.CheckedAt))
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "PACKAGE\tVERSION\tPROBLEM\tADVISORY\tUPDATE TO\tFOUND")
		for _, f := range v.Findings {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", f.Package, f.Version, f.Severity, f.Rule, dashIfEmpty(f.Fixed), f.FoundAt.Local().Format("Jan 2 2006"))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if v.Message != "" {
		fmt.Printf("\n%s\n", v.Message)
	}
	if v.OverdueSince != nil {
		fmt.Printf("\nThere has been no result since %s; tell your platform team.\n", v.OverdueSince.Local().Format("Jan 2 2006"))
	}
	return nil
}
