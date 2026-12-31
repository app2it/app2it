package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

// Organizations, teams and project access.

func newProjectsCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "projects",
		Short: "List the projects you can access and your role on each",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				projects, err := api.ListProjects(ctx, all)
				if err != nil {
					return err
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "PROJECT\tTYPE\tROLE\tCREATED")
				for _, p := range projects {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Slug, cmp.Or(p.Kind, models.KindApp), p.Role, ago(p.CreatedAt))
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "platform admins: every project")
	var confirm, reason string
	del := &cobra.Command{
		Use:   "delete <slug> --confirm <slug>",
		Short: "Delete a project: its app, previews, jobs, environment and code",
		Long: `Deletes a project. Its app, previews, jobs, environment variables,
release bundles and git repository are removed in the background, usually
within 10 minutes. The name can be used again after that. Only the project's owner (or an admin) can
delete it. A project with a database must have it removed first with
"app2it db destroy"; "app2it projects export" takes a copy of everything. Deletion is recorded in the audit log with the reason.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			slug := args[0]
			if confirm != slug {
				return fmt.Errorf("this permanently deletes %s; rerun with --confirm %s", slug, slug)
			}
			return adminCall(func(ctx context.Context, api *client.Client) error {
				if _, err := api.DeleteProject(ctx, slug, confirm, reason); err != nil {
					return err
				}
				fmt.Printf("Deleted %s. Its app, previews and code are being removed. The name can be used again in about 10 minutes.\n", slug)
				return nil
			})
		},
	}
	del.Flags().StringVar(&confirm, "confirm", "", "the project slug, to confirm deletion")
	del.Flags().StringVar(&reason, "reason", "", "why it is deleted (kept in the audit log)")
	cmd.AddCommand(del, newProjectExportCmd())
	return cmd
}

func newOrgsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "orgs",
		Short: "List your organizations",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				orgs, err := api.ListOrgs(ctx)
				if err != nil {
					return err
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ORG\tNAME\tYOUR ROLE")
				for _, o := range orgs {
					role := o.Role
					if role == "" {
						role = "(admin)"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\n", o.Slug, o.Name, role)
				}
				return tw.Flush()
			})
		},
	}
}

func newOrgCmd() *cobra.Command {
	org := &cobra.Command{
		Use:   "org",
		Short: "Manage an organization: create | show | add | remove | quota",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	var name string
	create := &cobra.Command{
		Use:   "create <org>",
		Short: "Create an organization (platform admins)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				o, err := api.CreateOrg(ctx, args[0], name)
				if err == nil {
					fmt.Printf("Created organization %s. Add its first owner with: app2it org add %s <email> --owner\n", o.Slug, o.Slug)
				}
				return err
			})
		},
	}
	create.Flags().StringVar(&name, "name", "", "display name")
	show := &cobra.Command{
		Use:   "show <org>",
		Short: "Show an organization's members and teams",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				o, err := api.GetOrg(ctx, args[0])
				if err != nil {
					return err
				}
				fmt.Printf("%s (%s)\n\nMembers:\n", o.Name, o.Slug)
				for _, m := range o.Members {
					fmt.Printf("  %-32s %s\n", m.Email, m.Role)
				}
				fmt.Println("\nTeams:")
				if len(o.Teams) == 0 {
					fmt.Println("  none")
				}
				for _, t := range o.Teams {
					linked := ""
					if t.SCIMGroupID != "" {
						linked = " (members from your identity provider)"
					}
					fmt.Printf("  %s%s: %s\n", t.Slug, linked, strings.Join(t.Members, ", "))
				}
				return nil
			})
		},
	}
	var owner bool
	add := &cobra.Command{
		Use:   "add <org> <email|id>",
		Short: "Add a member to an organization, or change their role (--owner)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			role := "member"
			if owner {
				role = "owner"
			}
			return adminCall(func(ctx context.Context, api *client.Client) error {
				err := api.SetOrgMember(ctx, args[0], args[1], role)
				if err == nil {
					fmt.Printf("%s is now %s of %s.\n", args[1], map[string]string{"owner": "an owner", "member": "a member"}[role], args[0])
				}
				return err
			})
		},
	}
	add.Flags().BoolVar(&owner, "owner", false, "make them an owner: they manage the organization and own its projects")
	remove := &cobra.Command{
		Use:   "remove <org> <email|id>",
		Short: "Remove a member from an organization and its teams",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				err := api.RemoveOrgMember(ctx, args[0], args[1])
				if err == nil {
					fmt.Printf("Removed %s from %s.\n", args[1], args[0])
				}
				return err
			})
		},
	}
	org.AddCommand(create, show, add, remove, newOrgQuotaCmd())
	return org
}

func printTeam(t *client.TeamInfo) {
	members := strings.Join(t.Members, ", ")
	if members == "" {
		members = "none"
	}
	fmt.Printf("Team %s: %s\n", t.Slug, members)
}

func newTeamCmd() *cobra.Command {
	team := &cobra.Command{
		Use:   "team",
		Short: "Manage teams: create | delete | add | remove | link | unlink",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	var name string
	create := &cobra.Command{
		Use:   "create <org> <team>",
		Short: "Create a team (organization owners)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				t, err := api.CreateTeam(ctx, args[0], args[1], name)
				if err == nil {
					printTeam(t)
				}
				return err
			})
		},
	}
	create.Flags().StringVar(&name, "name", "", "display name")
	member := func(use, short string, add bool) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.ExactArgs(3),
			RunE: func(_ *cobra.Command, args []string) error {
				return adminCall(func(ctx context.Context, api *client.Client) error {
					t, err := api.SetTeamMember(ctx, args[0], args[1], args[2], add)
					if err == nil {
						printTeam(t)
					}
					return err
				})
			},
		}
	}
	link := &cobra.Command{
		Use:   "link <org> <team> <scim-group>",
		Short: "Take the team's members from a group your identity provider pushes (SCIM)",
		Args:  cobra.ExactArgs(3),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				t, err := api.LinkTeam(ctx, args[0], args[1], args[2])
				if err == nil {
					printTeam(t)
				}
				return err
			})
		},
	}
	unlink := &cobra.Command{
		Use:   "unlink <org> <team>",
		Short: "Stop taking the team's members from a SCIM group",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				t, err := api.LinkTeam(ctx, args[0], args[1], "")
				if err == nil {
					printTeam(t)
				}
				return err
			})
		},
	}
	del := &cobra.Command{
		Use:   "delete <org> <team>",
		Short: "Delete a team and its project grants",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				err := api.DeleteTeam(ctx, args[0], args[1])
				if err == nil {
					fmt.Printf("Deleted team %s.\n", args[1])
				}
				return err
			})
		},
	}
	team.AddCommand(create, del, member("add <org> <team> <email|id>", "Add a member to a team", true),
		member("remove <org> <team> <email|id>", "Remove a member from a team", false), link, unlink)
	return team
}

func newAccessCmd() *cobra.Command {
	var project string
	printAccess := func(slug string, entries []client.AccessEntry) {
		if len(entries) == 0 {
			fmt.Printf("No team has access to %s (its owner and organization owners always do).\n", slug)
			return
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TEAM\tROLE")
		for _, e := range entries {
			fmt.Fprintf(tw, "%s\t%s\n", e.Team, e.Role)
		}
		_ = tw.Flush()
	}
	run := func(fn func(ctx context.Context, api *client.Client, slug string) ([]client.AccessEntry, error)) error {
		slug, err := resolveProject(project)
		if err != nil {
			return err
		}
		return adminCall(func(ctx context.Context, api *client.Client) error {
			entries, err := fn(ctx, api, slug)
			if err == nil {
				printAccess(slug, entries)
			}
			return err
		})
	}
	access := &cobra.Command{
		Use:   "access",
		Short: "Show or change which teams can access a project: access | grant | revoke",
		Long: `Teams get a role on a project: viewer (read), builder (also push, deploy,
change environment variables) or maintainer (also settings and the database).
The project's owner and its organization's owners can change access.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return run(func(ctx context.Context, api *client.Client, slug string) ([]client.AccessEntry, error) {
				return api.ListAccess(ctx, slug)
			})
		},
	}
	grant := &cobra.Command{
		Use:   "grant <team> <viewer|builder|maintainer>",
		Short: "Give a team a role on the project",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return run(func(ctx context.Context, api *client.Client, slug string) ([]client.AccessEntry, error) {
				return api.SetAccess(ctx, slug, args[0], args[1])
			})
		},
	}
	revoke := &cobra.Command{
		Use:   "revoke <team>",
		Short: "Remove a team's access to the project",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return run(func(ctx context.Context, api *client.Client, slug string) ([]client.AccessEntry, error) {
				return api.SetAccess(ctx, slug, args[0], "")
			})
		},
	}
	access.AddCommand(grant, revoke)
	addProjectFlag(access, &project)
	access.PersistentFlags().AddFlagSet(access.Flags())
	return access
}

func newServiceAccountCmd() *cobra.Command {
	sa := &cobra.Command{
		Use:     "service-account",
		Aliases: []string{"sa"},
		Short:   "Service accounts for CI: create | list | token | delete",
		Long: `Service accounts are organization members for automation. They never sign
in with single sign-on; give one a role by adding it to a team
(app2it team add <org> <team> <name>.<org>@service.invalid), then issue it a
scoped token.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	create := &cobra.Command{
		Use:   "create <org> <name>",
		Short: "Create a service account (organization owners)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				a, err := api.CreateServiceAccount(ctx, args[0], args[1])
				if err == nil {
					fmt.Printf("Created %s. Add it to a team to give it a role:\n  app2it team add %s <team> %s\n", a.Name, args[0], a.Email)
				}
				return err
			})
		},
	}
	list := &cobra.Command{
		Use:   "list <org>",
		Short: "List an organization's service accounts",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				accounts, err := api.ListServiceAccounts(ctx, args[0])
				if err != nil {
					return err
				}
				for _, a := range accounts {
					fmt.Printf("%s\t%s\n", a.Name, a.Email)
				}
				return nil
			})
		},
	}
	var req models.CreateTokenRequest
	token := &cobra.Command{
		Use:   "token <org> <name>",
		Short: "Issue a token for a service account (shown once)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				res, err := api.ServiceAccountToken(ctx, args[0], args[1], req)
				if err == nil {
					printNewToken(res)
				}
				return err
			})
		},
	}
	token.Flags().StringVar(&req.Name, "name", "", "token name (default: ci)")
	addScopeFlags(token, &req)
	del := &cobra.Command{
		Use:   "delete <org> <name>",
		Short: "Delete a service account; its tokens stop working",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				err := api.DeleteServiceAccount(ctx, args[0], args[1])
				if err == nil {
					fmt.Printf("Deleted %s.\n", args[1])
				}
				return err
			})
		},
	}
	sa.AddCommand(create, list, token, del)
	return sa
}
