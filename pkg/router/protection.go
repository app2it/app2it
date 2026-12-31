package router

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
)

// Protections is the store data routing reads for app2it-managed
// authentication; store.Store satisfies it.
type Protections interface {
	GetAppAuthPolicy(ctx context.Context, projectID string) (*models.AppAuthPolicy, error)
	ListPreviews(ctx context.Context, projectID string) ([]*models.Preview, error)
	GetProjectByID(ctx context.Context, id string) (*models.Project, error)
}

// projectIDPattern is what edge.js accepts in an "a:" route value.
var projectIDPattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// protected reports whether projectID uses app2it sign-in. Without a store
// nothing is protected.
func (r *Router) protected(ctx context.Context, projectID string) (bool, error) {
	if r.Protections == nil || projectID == "" {
		return false, nil
	}
	policy, err := r.Protections.GetAppAuthPolicy(ctx, projectID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read protection of %s: %w", projectID, err)
	}
	if policy.Protected && !projectIDPattern.MatchString(projectID) {
		return false, fmt.Errorf("project ID %q cannot be routed", projectID)
	}
	return policy.Protected, nil
}

// routeValue is the route-store value of a host: "a:<project ID>:<domain>"
// when the project uses app2it sign-in, "p:<domain>" for a private
// host, otherwise the domain. A page has pageTarget in place of the domain. A project
// out of service gets outagePrefix before any of them.
// Call it inside a mutation, after the store ETag is read, so a concurrent
// write by ApplyProtection forces a retry. That does not cover a setting
// that changes before ApplyProtection finds the host written: a caller
// writing a new host rechecks the setting afterwards (see Publish).
func (r *Router) routeValue(ctx context.Context, access deployer.RouteAccess, domain string) (string, error) {
	outage, err := r.outage(ctx, access)
	if err != nil {
		return "", err
	}
	protected, err := r.protected(ctx, access.ProjectID)
	switch {
	case err != nil:
		return "", err
	case protected:
		return outage + "a:" + access.ProjectID + ":" + domain, nil
	case access.Private:
		return outage + "p:" + domain, nil
	}
	return outage + domain, nil
}

// outage is the prefix for a host whose project is out of service, or "".
func (r *Router) outage(ctx context.Context, access deployer.RouteAccess) (string, error) {
	if r.Protections == nil || access.ProjectID == "" {
		return "", nil
	}
	p, err := r.Protections.GetProjectByID(ctx, access.ProjectID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read whether %s is in service: %w", access.ProjectID, err)
	}
	return outagePrefix(p, access.Private), nil
}

// ApplyProtection rewrites the project's existing hosts (live, next and
// previews) to match its stored settings: sign-in protection, maintenance and
// disabled. Call it after one changes. Each host is rewritten in its own mutation that reads the
// setting after the store ETag, as Publish does, so neither can leave a
// stale value behind. A project whose update fails stays pending until a
// later call succeeds; Run retries it.
func (r *Router) ApplyProtection(ctx context.Context, p *models.Project) error {
	return r.applyProtectionKnown(ctx, p, nil)
}

// applyProtectionKnown is ApplyProtection with the route store's current
// values already listed (nil if not). A host whose listed value is already
// right costs no API call; the rest are rewritten as ApplyProtection does.
// Route store API calls are billed per call, so the startup backfill and the
// periodic sweep list the store once instead of reading every host. known is
// updated with what is written.
func (r *Router) applyProtectionKnown(ctx context.Context, p *models.Project, known map[string]string) error {
	err := r.applyProtection(ctx, p, known)
	r.setPending(p.ID, err != nil)
	return err
}

// setPending records whether projectID needs its protection reapplied.
func (r *Router) setPending(projectID string, pending bool) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if !pending {
		delete(r.pending, projectID)
		return
	}
	if r.pending == nil {
		r.pending = map[string]bool{}
	}
	r.pending[projectID] = true
}

// pendingProjects returns the IDs of projects awaiting a retry.
func (r *Router) pendingProjects() []string {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	ids := make([]string, 0, len(r.pending))
	for id := range r.pending {
		ids = append(ids, id)
	}
	return ids
}

func (r *Router) applyProtection(ctx context.Context, p *models.Project, known map[string]string) error {
	if r.Protections == nil {
		return nil
	}
	labels, err := r.projectLabels(ctx, p)
	if err != nil {
		return err
	}
	for _, label := range labels {
		if known != nil {
			current := known[label]
			if current == "" {
				continue // no such host
			}
			want, err := r.routeValue(ctx, deployer.RouteAccess{ProjectID: p.ID, Private: label != p.Slug}, routeDomain(current))
			if err == nil && want == current {
				continue
			}
		}
		err := r.mutate(ctx, func(tag *string) error {
			current, err := r.readKey(ctx, label)
			if err != nil || current == "" {
				return err
			}
			domain := routeDomain(current)
			if !originPattern.MatchString(domain) && domain != pageTarget(p.ID) {
				return fmt.Errorf("route value %q is not an origin", current)
			}
			want, err := r.routeValue(ctx, deployer.RouteAccess{ProjectID: p.ID, Private: label != p.Slug}, domain)
			if err != nil || want == current {
				return err
			}
			_, err = r.Keys.PutKey(ctx, &cloudfrontkeyvaluestore.PutKeyInput{KvsARN: aws.String(r.KVSARN), IfMatch: tag, Key: aws.String(label), Value: aws.String(want)})
			if err == nil && known != nil {
				known[label] = want
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("apply protection to %s: %w", label, err)
		}
	}
	return nil
}

// projectLabels are the hosts a project can have: live, next and previews. A
// page has only its live host.
func (r *Router) projectLabels(ctx context.Context, p *models.Project) ([]string, error) {
	if p.IsPage() {
		return []string{p.Slug}, nil
	}
	labels := []string{p.Slug, models.NextLabel(p.Slug)}
	if r.Protections == nil {
		return labels, nil
	}
	previews, err := r.Protections.ListPreviews(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("list previews of %s: %w", p.Slug, err)
	}
	for _, pv := range previews {
		if pv.Label != "" {
			labels = append(labels, pv.Label)
		}
	}
	return labels, nil
}

// routeDomain is the origin domain, or page target, of a route value of any form.
func routeDomain(value string) string {
	value = inService(value)
	if rest, ok := strings.CutPrefix(value, "a:"); ok {
		_, domain, _ := strings.Cut(rest, ":")
		return domain
	}
	return strings.TrimPrefix(value, "p:")
}

// routeState is what route reconciliation depends on for each project: its
// slug, whether it uses app2it sign-in, and whether it is out of service.
func routeState(ctx context.Context, st store.Store) (map[string]string, error) {
	projects, err := st.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	protected, err := st.ListAppProtectedProjects(ctx)
	if err != nil {
		return nil, err
	}
	state := make(map[string]string, len(projects))
	for _, p := range projects {
		state[p.ID] = p.Slug
	}
	for _, id := range protected {
		if _, ok := state[id]; ok {
			state[id] += " protected"
		}
	}
	for _, p := range projects {
		if outage := outagePrefix(p, false); outage != "" {
			state[p.ID] += " " + outage
		}
	}
	return state, nil
}
