package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/models"
)

// adminCall runs fn with the logged-in client and a request timeout.
func adminCall(fn func(ctx context.Context, api *client.Client) error) error {
	api, err := loggedIn()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return fn(ctx, api)
}

func newAdminUsersCmd() *cobra.Command {
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "users",
		Short: "List users (--all includes deleted ones)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				users, err := api.ListUsers(ctx, all)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(users)
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "EMAIL\tSTATUS\tADMIN\tPROJECTS\tCREATED\tLAST TOKEN USE")
				for _, u := range users {
					used := "never"
					if u.LastTokenUse != nil {
						used = ago(*u.LastTokenUse)
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", u.Email, u.Status, yesNo(u.IsAdmin), u.ProjectCount, ago(u.CreatedAt), used)
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "include deleted and erased users")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON, with user IDs")
	return cmd
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func printUser(u *models.UserSummary) {
	if u.ErasedAt != nil {
		fmt.Println(u.Email) // already has the ID
	} else {
		fmt.Printf("%s (%s)\n", u.Email, u.ID)
	}
	fmt.Printf("  Status:   %s\n", u.Status)
	fmt.Printf("  Admin:    %s\n", yesNo(u.IsAdmin))
	fmt.Printf("  Created:  %s\n", u.CreatedAt.Local().Format(time.RFC1123))
	if u.DisabledAt != nil && u.DeletedAt == nil {
		fmt.Printf("  Disabled: %s\n", u.DisabledAt.Local().Format(time.RFC1123))
	}
	if u.ErasedAt != nil {
		fmt.Printf("  Erased:   %s\n", u.ErasedAt.Local().Format(time.RFC1123))
	}
	if u.DeletedAt != nil {
		reason := ""
		if u.DeleteReason != "" {
			reason = ": " + u.DeleteReason
		}
		fmt.Printf("  Deleted:  %s by %s%s\n", u.DeletedAt.Local().Format(time.RFC1123), u.DeletedBy, reason)
	}
	projects := "none"
	if len(u.Projects) > 0 {
		projects = strings.Join(u.Projects, ", ")
	}
	fmt.Printf("  Projects: %s\n", projects)
}

func newAdminUserCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "user <email|id>",
		Short: "Show a user, including deleted ones",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				u, err := api.GetUser(ctx, args[0])
				if err == nil {
					printUser(u)
				}
				return err
			})
		},
	}
}

func newAdminSetDisabledCmd(disabled bool) *cobra.Command {
	use, short := "enable <email|id>", "Restore a disabled user's API and Git access"
	if disabled {
		use, short = "disable <email|id>", "Block a user's API and Git access at once, keeping everything else"
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				u, err := api.SetUserDisabled(ctx, args[0], disabled)
				if err != nil {
					return err
				}
				fmt.Printf("%s is now %s.\n", u.Email, u.Status)
				if disabled {
					fmt.Println("Their tokens are kept but rejected; Git checks may take up to 30 seconds to notice.")
				}
				return nil
			})
		},
	}
}

func newAdminDeleteCmd() *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "delete <email|id> --reason <text>",
		Short: "Soft-delete a user: revoke all access and keep the record",
		Long: `Soft-delete a user. Their tokens are revoked and they are hidden from
"app2it admin users"; the record, who deleted it, when and why are kept. Their
projects keep running and are listed by "app2it admin projects --needs-owner"
until transferred. A deleted user cannot be restored.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				u, err := api.DeleteUser(ctx, args[0], reason)
				if err != nil {
					return err
				}
				fmt.Printf("Deleted %s.\n", u.Email)
				if len(u.Projects) > 0 {
					fmt.Printf("Their projects need a new owner: %s\n", strings.Join(u.Projects, ", "))
					fmt.Println("Transfer each with: app2it admin transfer <slug> --to <email>")
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why the user is deleted (required; kept in the record and audit log)")
	_ = cmd.MarkFlagRequired("reason")
	return cmd
}

func newAdminEraseCmd() *cobra.Command {
	var confirm string
	cmd := &cobra.Command{
		Use:   "erase <email|id> --confirm <email>",
		Short: "Erase a deleted user's name and email address for good",
		Long: `Erase the personal data of a user who is already deleted: their name, email
address, sign-in, deletion reason and provisioning record. Their ID stays, and
no log is changed: the audit log names people by ID, and from then on shows
"erased user (<id>)". The email address can be used for a new account, which
inherits nothing. This can't be undone.

It doesn't cover IP addresses in the audit log, database backups (7 days),
what the apps stored themselves, or names in Git commits.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				u, err := api.EraseUser(ctx, args[0], confirm)
				if err != nil {
					return err
				}
				fmt.Printf("Erased. app2it now shows this account as %q.\n", u.Email)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&confirm, "confirm", "", "the user's email address, to confirm (required)")
	_ = cmd.MarkFlagRequired("confirm")
	return cmd
}

func newAdminResetTokensCmd() *cobra.Command {
	var issue bool
	var name string
	cmd := &cobra.Command{
		Use:   "reset-tokens <email|id>",
		Short: "Revoke all of a user's tokens (--issue prints a replacement once)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				res, err := api.ResetUserTokens(ctx, args[0], models.ResetTokensRequest{Issue: issue, Name: name})
				if err != nil {
					return err
				}
				fmt.Printf("Revoked %d token(s).\n", res.Revoked)
				if res.Token != "" {
					fmt.Println("Their replacement token, shown only once:")
					fmt.Println()
					fmt.Println("  " + res.Token)
					fmt.Println()
				}
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&issue, "issue", false, "issue a replacement token")
	cmd.Flags().StringVar(&name, "name", "", "name of the replacement token")
	return cmd
}

func newAdminLinkSSOCmd() *cobra.Command {
	var subject string
	var replace bool
	cmd := &cobra.Command{
		Use:   "link-sso <email|id> --subject <id>",
		Short: "Link a user to their identity provider user ID (for providers that don't verify email)",
		Long: `Link an app2it account to the identity provider's user ID (the OIDC "sub"
claim; in Okta, the user ID that starts with 00u). The user's first sign-in
then matches by that ID and needs no verified email address. Users that Okta
provisions over SCIM are linked automatically.`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				u, err := api.LinkUserSSO(ctx, args[0], models.LinkSSORequest{Subject: subject, Replace: replace})
				if err != nil {
					return err
				}
				fmt.Printf("Linked %s to sign-in subject %s.\n", u.Email, u.SSOSubject)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&subject, "subject", "", "the identity provider's user ID (required)")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace an existing link")
	_ = cmd.MarkFlagRequired("subject")
	return cmd
}

func newAdminProjectsCmd() *cobra.Command {
	var needsOwner, deleted, asJSON bool
	cmd := &cobra.Command{
		Use:   "projects",
		Short: "List every project and its owner (--needs-owner: only orphaned ones; --deleted: deleted ones)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if deleted {
				return listDeletedProjects(asJSON)
			}
			return adminCall(func(ctx context.Context, api *client.Client) error {
				projects, err := api.ListAdminProjects(ctx, needsOwner)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(projects)
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "PROJECT\tOWNER\tOWNER STATUS\tNEEDS OWNER\tCREATED")
				for _, p := range projects {
					owner, status := p.OwnerEmail, p.OwnerStatus
					if owner == "" {
						owner, status = "-", "-"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", p.Slug, owner, status, yesNo(p.NeedsOwner), ago(p.CreatedAt))
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&needsOwner, "needs-owner", false, "only projects without an owner or whose owner is deleted")
	cmd.Flags().BoolVar(&deleted, "deleted", false, "deleted projects: who deleted them and why, whether cleanup is done, and when backups expire")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.MarkFlagsMutuallyExclusive("needs-owner", "deleted")
	return cmd
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func listDeletedProjects(asJSON bool) error {
	return adminCall(func(ctx context.Context, api *client.Client) error {
		projects, err := api.ListDeletedProjects(ctx)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(projects)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "PROJECT\tID\tDELETED\tBY\tCLEANUP\tBACKUPS GONE BY\tREASON")
		for _, p := range projects {
			cleanup, expire := "running", "-"
			if p.CleanedAt != nil {
				cleanup = "done"
			}
			if p.BackupsExpireAt != nil {
				expire = p.BackupsExpireAt.UTC().Format(time.DateOnly)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.Slug, p.ID, p.DeletedAt.UTC().Format(time.DateOnly), orDash(p.DeletedBy), cleanup, expire, orDash(p.Reason))
		}
		return tw.Flush()
	})
}

func newAdminAppsCmd() *cobra.Command {
	var attention, asJSON bool
	cmd := &cobra.Command{
		Use:   "apps",
		Short: "The app inventory: every app's owner, sign-in, people, last deploy and checks",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				inv, err := api.AppInventory(ctx)
				if err != nil {
					return err
				}
				apps := inv.Apps
				if attention {
					apps = apps[:0:0]
					for _, a := range inv.Apps {
						if len(a.Attention) > 0 {
							apps = append(apps, a)
						}
					}
				}
				if asJSON {
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(models.AppInventory{PeopleDays: inv.PeopleDays, Apps: apps})
				}
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintf(tw, "APP\tOWNER\tSIGN-IN\tPEOPLE (%dD)\tLAST DEPLOY\tCHECKS\tNEEDS ATTENTION\n", inv.PeopleDays)
				for _, a := range apps {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", inventoryName(a), dashIfEmpty(a.OwnerEmail), inventorySignIn(a),
						inventoryPeople(a), inventoryLatest(a), inventoryChecks(a), dashIfEmpty(strings.Join(a.Attention, "; ")))
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&attention, "attention", false, "only apps that need attention")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// inventoryName is the app's slug, and whether it is out of service.
func inventoryName(a models.AppInventoryItem) string {
	switch {
	case a.Disabled != nil:
		return a.Slug + " (disabled)"
	case a.Maintenance != nil:
		return a.Slug + " (in maintenance)"
	}
	return a.Slug
}

func inventorySignIn(a models.AppInventoryItem) string {
	switch {
	case a.Protected:
		return "protected"
	case a.PublicAllowed:
		return "public (allowed)"
	default:
		return "public"
	}
}

func inventoryPeople(a models.AppInventoryItem) string {
	if a.People == nil {
		return "-"
	}
	if !a.Protected {
		return "n/a"
	}
	return strconv.Itoa(*a.People)
}

func inventoryLatest(a models.AppInventoryItem) string {
	if a.Latest == nil {
		return "never"
	}
	return strings.ToLower(string(a.Latest.Status)) + " " + ago(a.Latest.CreatedAt)
}

func inventoryChecks(a models.AppInventoryItem) string {
	if len(a.Checks) == 0 {
		return "-"
	}
	var bad []string
	for _, c := range a.Checks {
		if c.Result != models.CheckPassed {
			bad = append(bad, c.Check+" "+c.Result)
		}
	}
	if len(bad) == 0 {
		return "passed"
	}
	return strings.Join(bad, ", ")
}

func newAdminTransferCmd() *cobra.Command {
	var to string
	cmd := &cobra.Command{
		Use:   "transfer <project> --to <email|id>",
		Short: "Give a project to another active user",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				p, err := api.TransferProject(ctx, args[0], to)
				if err == nil {
					fmt.Printf("%s now belongs to %s.\n", p.Slug, p.OwnerEmail)
				}
				return err
			})
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "the new owner (required)")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

func newAdminAllowPublicCmd() *cobra.Command {
	var reason string
	var revoke bool
	cmd := &cobra.Command{
		Use:   "allow-public <project> [--reason <text>]",
		Short: "Allow a project to be public, or answer its request; --revoke takes it back or declines",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				if err := api.SetProjectPublic(ctx, args[0], !revoke, reason); err != nil {
					return err
				}
				a, err := api.GetAppAuth(ctx, args[0])
				if err != nil {
					return err
				}
				if revoke {
					fmt.Printf("%s must use sign-in.\n", args[0])
				} else if a.Protected {
					fmt.Printf("%s may be public. Its sign-in is still on; turn it off with: app2it protect off --project %s\n", args[0], args[0])
				} else {
					fmt.Printf("%s is public: anyone with the link can use it.\n", args[0])
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why this app may be public (default: the reason in its request)")
	cmd.Flags().BoolVar(&revoke, "revoke", false, "remove the permission, or decline a request")
	return cmd
}

// auditPage is how many events each request fetches.
const auditPage = 1000

func newAdminAuditCmd() *cobra.Command {
	var after int64
	var limit int
	var asJSON, verify bool
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Show the audit log (--verify checks its hash chain from the start)",
		Long: `Show the newest events of the append-only audit log, newest last: who did what,
to which user or project, and from which address. --after reads on from an
event instead, and --limit 0 shows the whole log.

--verify reads the whole log and recomputes its hash chain, which detects any
event that was changed, removed or reordered. --json prints one event per line
(for a SIEM or archive), as stored: people are named by ID only, and
"app2it admin users --all --json" says whose they are.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				if verify {
					return verifyAudit(ctx, api)
				}
				if limit > 0 && !cmd.Flags().Changed("after") {
					// Sequence numbers have no gaps, so the newest one says
					// where to start.
					newest, err := api.LatestAuditEvents(ctx, 1)
					if err != nil {
						return err
					}
					if len(newest) > 0 {
						after = max(0, newest[0].Seq-int64(limit))
					}
				}
				return printAudit(ctx, api, after, limit, asJSON)
			})
		},
	}
	cmd.Flags().Int64Var(&after, "after", 0, "show the events after this sequence number, not the newest")
	cmd.Flags().IntVar(&limit, "limit", 100, "number of events to show (0 for all)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print events as JSON lines")
	cmd.Flags().BoolVar(&verify, "verify", false, "verify the whole log's hash chain")
	return cmd
}

func printAudit(ctx context.Context, api *client.Client, after int64, limit int, asJSON bool) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if !asJSON {
		fmt.Fprintln(tw, "SEQ\tTIME\tACTOR\tACTION\tTARGET\tSOURCE\tDETAIL")
	}
	enc := json.NewEncoder(os.Stdout)
	shown := 0
	for limit == 0 || shown < limit {
		page := auditPage
		if limit > 0 && limit-shown < page {
			page = limit - shown
		}
		events, err := api.ListAuditEvents(ctx, after, page)
		if err != nil {
			return err
		}
		for _, e := range events {
			if asJSON {
				if err := enc.Encode(e.AuditEvent); err != nil {
					return err
				}
				continue
			}
			var detail []string
			for _, k := range sortedKeys(e.Detail) {
				detail = append(detail, k+"="+nameOf(e, e.Detail[k]))
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", e.Seq, e.Time.Local().Format("2006-01-02 15:04:05"),
				e.Actor, e.Action, targetOf(e), e.Source, strings.Join(detail, " "))
		}
		shown += len(events)
		if len(events) < page {
			break
		}
		after = events[len(events)-1].Seq
	}
	if asJSON {
		return nil
	}
	return tw.Flush()
}

// targetOf describes what an event was done to, such as "user ada@example.com"
// or "erased user (usr_1)".
func targetOf(e models.AuditEntry) string {
	name := nameOf(e, e.TargetID)
	if name == models.ErasedEmail(e.TargetID) {
		return name
	}
	return e.TargetType + " " + name
}

// nameOf returns the email address of the user with that ID, or value itself.
func nameOf(e models.AuditEntry, value string) string {
	if email := e.Names[value]; email != "" {
		return email
	}
	return value
}

func verifyAudit(ctx context.Context, api *client.Client) error {
	var after int64
	hash := ""
	for {
		events, err := api.ListAuditEvents(ctx, after, auditPage)
		if err != nil {
			return err
		}
		stored := make([]*models.AuditEvent, len(events))
		for i := range events {
			stored[i] = &events[i].AuditEvent
		}
		if hash, err = models.VerifyAuditChain(stored, after, hash); err != nil {
			return fmt.Errorf("audit log is NOT intact: %w", err)
		}
		if len(events) > 0 {
			after = events[len(events)-1].Seq
		}
		if len(events) < auditPage {
			break
		}
	}
	if after == 0 {
		fmt.Println("The audit log is empty.")
		return nil
	}
	fmt.Printf("Audit log intact: %d events; event %d has hash %s\n", after, after, hash)
	fmt.Println("Record that hash outside app2it. Someone able to rewrite the whole log could")
	fmt.Println("rebuild a valid chain, but not one where this event keeps this hash.")
	return nil
}

func newAdminSCIMTokenCmd() *cobra.Command {
	var revoke bool
	var days int
	cmd := &cobra.Command{
		Use:   "scim-token",
		Short: "Create the identity provider's SCIM provisioning token (--revoke turns provisioning off)",
		Long: `Create the bearer token your identity provider (Okta) uses for SCIM
provisioning. It is shown once; paste it with the printed base URL into the
provider's provisioning settings. Earlier tokens keep working for 24 hours,
so provisioning continues while you update the provider. --expires sets the
lifetime in days (30, 90, 180 or 365; 0 never expires). The console's
Identity & provisioning page does the same and shows each token's state.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				if revoke {
					if err := api.RevokeSCIMToken(ctx); err != nil {
						return err
					}
					fmt.Println("SCIM provisioning is off: the token was revoked.")
					return nil
				}
				res, err := api.RotateSCIMToken(ctx, days)
				if err != nil {
					return err
				}
				fmt.Println("SCIM base URL: " + res.BaseURL)
				if res.ExpiresAt != nil {
					fmt.Println("Expires: " + res.ExpiresAt.Format("2006-01-02 15:04 MST"))
				} else {
					fmt.Println("Expires: never")
				}
				fmt.Println("SCIM token, shown only once (earlier tokens keep working for 24 hours):")
				fmt.Println()
				fmt.Println("  " + res.Token)
				fmt.Println()
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&revoke, "revoke", false, "revoke every token and turn provisioning off")
	cmd.Flags().IntVar(&days, "expires", 90, "token lifetime in days: 30, 90, 180 or 365; 0 never expires")
	return cmd
}
