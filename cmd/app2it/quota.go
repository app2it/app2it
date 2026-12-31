package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

// Quotas.

const quotaHelp = `Kinds: org_projects (projects in the organization), user_projects (projects
each member may own here), user_pages (pages each member may own here,
counted apart from projects), org_builds (builds running at once in the
organization), project_builds (builds running at once per project).
Values: a number, "unlimited" (org_projects and org_builds only), or
"inherit" to fall back to the ceiling.`

// parseQuotaSetting parses kind=value; a nil value means inherit.
func parseQuotaSetting(s string, allowInherit bool) (models.QuotaKind, *int, error) {
	k, v, ok := strings.Cut(s, "=")
	kind := models.QuotaKind(strings.TrimSpace(k))
	if !ok || !kind.Valid() {
		return "", nil, fmt.Errorf("%q: use kind=value with kind one of org_projects, user_projects, user_pages, org_builds, project_builds", s)
	}
	switch v = strings.TrimSpace(v); v {
	case "inherit":
		if !allowInherit {
			return "", nil, fmt.Errorf("%q: defaults cannot inherit", s)
		}
		return kind, nil, nil
	case "unlimited":
		n := models.Unlimited
		return kind, &n, kind.CheckValue(n)
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return "", nil, fmt.Errorf("%q: the value must be a number, unlimited or inherit", s)
	}
	return kind, &n, kind.CheckValue(n)
}

func quotaValue(n int) string {
	if n == models.Unlimited {
		return "unlimited"
	}
	return strconv.Itoa(n)
}

func printOrgQuota(q *client.OrgQuotaInfo) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Organization %s\n\n", q.Org.Slug)
	fmt.Fprintln(tw, "QUOTA\tIN USE\tLIMIT\tCEILING\tSET BY OWNERS")
	used := map[models.QuotaKind]string{
		models.QuotaOrgProjects:   strconv.Itoa(q.Usage.Projects),
		models.QuotaUserProjects:  "per member",
		models.QuotaUserPages:     "per member",
		models.QuotaOrgBuilds:     strconv.Itoa(q.Usage.ActiveBuilds),
		models.QuotaProjectBuilds: "per project",
	}
	for _, k := range models.QuotaKinds {
		set := "inherit"
		if v := q.Limits.Get(k); v != nil {
			set = quotaValue(*v)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", k, used[k], quotaValue(q.Effective.Get(k)), quotaValue(q.Ceilings.Get(k)), set)
	}
	if len(q.Members) > 0 {
		fmt.Fprintln(tw, "\nMEMBER\tOWNS\tLIMIT\tOWN LIMIT")
		for _, m := range q.Members {
			own := "-"
			if m.MemberLimit != nil {
				own = strconv.Itoa(*m.MemberLimit)
			}
			fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", m.Email, m.Owned, m.Limit, own)
		}
	}
	return tw.Flush()
}

func newOrgQuotaCmd() *cobra.Command {
	var sets, ceilings []string
	var member string
	var projects int
	var clear bool
	cmd := &cobra.Command{
		Use:   "quota <org>",
		Short: "Show or change an organization's quotas (owners and platform admins)",
		Long: `Shows the organization's project and build limits, current usage and each
member's owned projects. Owners lower limits within the ceilings a platform
admin sets; platform admins also change ceilings with --ceiling.

  app2it org quota payments
  app2it org quota payments --set org_projects=40 --set project_builds=1
  app2it org quota payments --ceiling org_builds=unlimited       (platform admins)
  app2it org quota payments --member ada@example.com --projects 20
  app2it org quota payments --member ada@example.com --clear

` + quotaHelp,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			org := args[0]
			if member == "" && (c.Flags().Changed("projects") || clear) {
				return fmt.Errorf("--projects and --clear need --member")
			}
			return adminCall(func(ctx context.Context, api *client.Client) error {
				var q *client.OrgQuotaInfo
				var err error
				switch {
				case member != "" && clear:
					q, err = api.SetMemberQuota(ctx, org, member, nil)
				case member != "":
					if !c.Flags().Changed("projects") {
						return fmt.Errorf("--member needs --projects N or --clear")
					}
					q, err = api.SetMemberQuota(ctx, org, member, &projects)
				case len(sets) > 0 || len(ceilings) > 0:
					q, err = setOrgQuota(ctx, api, org, sets, ceilings)
				default:
					q, err = api.OrgQuota(ctx, org)
				}
				if err != nil {
					return err
				}
				return printOrgQuota(q)
			})
		},
	}
	cmd.Flags().StringArrayVar(&sets, "set", nil, "set a limit, kind=value (repeatable)")
	cmd.Flags().StringArrayVar(&ceilings, "ceiling", nil, "platform admins: set a ceiling, kind=value (repeatable)")
	cmd.Flags().StringVar(&member, "member", "", "a member's email, with --projects or --clear")
	cmd.Flags().IntVar(&projects, "projects", 0, "with --member: projects they may own here")
	cmd.Flags().BoolVar(&clear, "clear", false, "with --member: use the organization's per-user limit again")
	return cmd
}

// setOrgQuota applies only the named changes to the current settings.
func setOrgQuota(ctx context.Context, api *client.Client, org string, sets, ceilings []string) (*client.OrgQuotaInfo, error) {
	cur, err := api.OrgQuota(ctx, org)
	if err != nil {
		return nil, err
	}
	limits := cur.Limits
	for _, s := range sets {
		k, v, err := parseQuotaSetting(s, true)
		if err != nil {
			return nil, err
		}
		limits.Set(k, v)
	}
	var newCeilings *models.QuotaOverrides
	if len(ceilings) > 0 {
		if cur.CeilingOverrides == nil {
			return nil, fmt.Errorf("only a platform admin can change ceilings")
		}
		c := *cur.CeilingOverrides
		for _, s := range ceilings {
			k, v, err := parseQuotaSetting(s, true)
			if err != nil {
				return nil, err
			}
			c.Set(k, v)
		}
		newCeilings = &c
	}
	return api.SetOrgQuota(ctx, org, limits, newCeilings)
}

func newAdminQuotaCmd() *cobra.Command {
	var sets []string
	cmd := &cobra.Command{
		Use:   "quota",
		Short: "Show every organization's quotas, or change the installation defaults",
		Long: `Shows the installation-wide defaults and each organization's limits and
usage. --set changes a default, which applies to every organization without
its own ceiling.

  app2it admin quota
  app2it admin quota --set org_projects=200 --set org_builds=unlimited

` + quotaHelp,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				all, err := api.AdminQuotas(ctx)
				if err != nil {
					return err
				}
				if len(sets) > 0 {
					d := all.Defaults
					for _, s := range sets {
						k, v, err := parseQuotaSetting(s, false)
						if err != nil {
							return err
						}
						switch k {
						case models.QuotaOrgProjects:
							d.OrgProjects = *v
						case models.QuotaUserProjects:
							d.UserProjects = *v
						case models.QuotaUserPages:
							d.UserPages = *v
						case models.QuotaOrgBuilds:
							d.OrgBuilds = *v
						default:
							d.ProjectBuilds = *v
						}
					}
					if all, err = api.SetQuotaDefaults(ctx, d); err != nil {
						return err
					}
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "DEFAULT\tVALUE")
				for _, k := range models.QuotaKinds {
					fmt.Fprintf(tw, "%s\t%s\n", k, quotaValue(all.Defaults.Get(k)))
				}
				fmt.Fprintln(tw, "\nORGANIZATION\tPROJECTS\tBUILDS RUNNING\tPER USER\tPER PROJECT")
				for _, o := range all.Orgs {
					fmt.Fprintf(tw, "%s\t%d/%s\t%d/%s\t%s\t%s\n", o.Org.Slug,
						o.Usage.Projects, quotaValue(o.Effective.OrgProjects),
						o.Usage.ActiveBuilds, quotaValue(o.Effective.OrgBuilds),
						quotaValue(o.Effective.UserProjects), quotaValue(o.Effective.ProjectBuilds))
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().StringArrayVar(&sets, "set", nil, "set a default, kind=value (repeatable)")
	return cmd
}
