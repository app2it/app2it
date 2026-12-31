package router

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
)

// prune removes old slug aliases only after all current project routes publish.
// routes is a listing of the store and desired holds the live hosts just
// synced. Every deletion rechecks the store owner under the global ETag, so a
// concurrent publication forces a retry, not a deletion.
func (r *Router) prune(ctx context.Context, st store.Store, routes, desired map[string]string) error {
	for label, value := range routes {
		if _, live := desired[label]; live || !models.ValidSlug(label) {
			continue
		}
		if id, ok := routeOwner(value); ok {
			// Next and preview hosts are common; only an orphan is worth a call.
			owned, err := ownsLabel(ctx, st, label, id)
			if err != nil {
				return fmt.Errorf("reconcile route %s: %w", label, err)
			}
			if owned {
				continue
			}
		}
		if err := r.pruneLabel(ctx, st, label); err != nil {
			return fmt.Errorf("reconcile route %s: %w", label, err)
		}
	}
	return nil
}

// pruneLabel deletes a host's route if no project uses it: an old slug, or a
// teardown that failed to remove it. Private and unrecognized values stay.
func (r *Router) pruneLabel(ctx context.Context, st store.Store, label string) error {
	return r.mutate(ctx, func(tag *string) error {
		current, err := r.readKey(ctx, label)
		if err != nil {
			return err
		}
		var used bool
		current = inService(current)
		if id, ok := routeOwner(current); ok {
			used, err = ownsLabel(ctx, st, label, id)
		} else if originPattern.MatchString(current) {
			used, err = r.servesLabel(ctx, st, label, current)
		} else {
			return nil
		}
		if err != nil || used {
			return err
		}
		_, err = r.Keys.DeleteKey(ctx, &cloudfrontkeyvaluestore.DeleteKeyInput{KvsARN: aws.String(r.KVSARN), Key: aws.String(label), IfMatch: tag})
		return err
	})
}

// servesLabel reports whether label is the slug of a project whose live
// endpoint is domain.
func (r *Router) servesLabel(ctx context.Context, st store.Store, label, domain string) (bool, error) {
	project, err := st.GetProjectBySlug(ctx, label)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	endpoint, err := r.liveEndpoint(ctx, project.ID)
	return endpoint != nil && aws.ToString(endpoint.DomainName) == domain, err
}

// ownsLabel reports whether label is a host of project id: its live slug,
// next host or a preview.
func ownsLabel(ctx context.Context, st store.Store, label, id string) (bool, error) {
	project, err := st.GetProjectByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if label == project.Slug || label == models.NextLabel(project.Slug) {
		return true, nil
	}
	previews, err := st.ListPreviews(ctx, id)
	if err != nil {
		return false, err
	}
	for _, pv := range previews {
		if pv.Label == label {
			return true, nil
		}
	}
	return false, nil
}

// routeOwner returns the project ID in a route value that names one: a
// project using app2it sign-in, or a page. It is false for other values and
// for ones that aren't well formed.
func routeOwner(value string) (string, bool) {
	value = inService(value)
	if id, ok := strings.CutPrefix(value, pagePrefix); ok {
		return id, projectIDPattern.MatchString(id)
	}
	rest, ok := strings.CutPrefix(value, "a:")
	if !ok {
		return "", false
	}
	id, domain, _ := strings.Cut(rest, ":")
	return id, projectIDPattern.MatchString(id) && (originPattern.MatchString(domain) || domain == pageTarget(id))
}

// sweepEvery is how many Run ticks pass between drift sweeps, which
// rewrite the drifted hosts of every protected project (daily at the
// default 30-second interval). A setting change is applied at once by
// ApplyProtection; the sweep only undoes changes made outside app2it, and
// each one lists the whole route store, which AWS bills per call.
const sweepEvery = 2880

// Run detects slug and protection changes without repeatedly calling AWS for
// unchanged projects. Startup backfill and deployment publication handle the initial state.
// A failed reconciliation is retried on the next tick; shutdown cancels work.
func (r *Router) Run(ctx context.Context, st store.Store, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	previous := r.backfilled
	for tick := 1; ; tick++ {
		previous = r.reconcile(ctx, st, previous, tick%sweepEvery == 0)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reconcile is one Run tick. It syncs the projects whose route state differs
// from previous (all of them when previous is nil), retries projects whose
// protection update failed and, when sweep is set, rewrites every protected
// project's hosts to undo drift. It returns the route state to compare against
// next time, in which a project that failed keeps its old state and so is
// synced again.
func (r *Router) reconcile(ctx context.Context, st store.Store, previous map[string]string, sweep bool) map[string]string {
	syncCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if previous == nil {
		if err := r.Backfill(syncCtx, st); err != nil {
			log.Printf("[router] reconcile routes: %v", err)
		} else {
			previous = r.backfilled
		}
	} else if current, err := routeState(syncCtx, st); err != nil {
		log.Printf("[router] reconcile routes: %v", err)
	} else {
		previous = r.syncChanges(syncCtx, st, previous, current)
	}
	pending := r.pendingProjects()
	ids := pending
	var known map[string]string
	if sweep {
		protected, err := st.ListAppProtectedProjects(syncCtx)
		if err != nil {
			log.Printf("[router] list protected projects: %v", err)
		}
		ids = append(ids, protected...)
		if len(protected) > 0 {
			if known, err = r.listRoutes(syncCtx); err != nil {
				log.Printf("[router] list routes: %v", err)
				known = nil // read each host instead
			}
		}
	}
	retry := map[string]bool{}
	for _, id := range pending {
		retry[id] = true
	}
	done := map[string]bool{}
	for _, id := range ids {
		if done[id] {
			continue
		}
		done[id] = true
		p, err := st.GetProjectByID(syncCtx, id)
		if errors.Is(err, store.ErrNotFound) {
			r.setPending(id, false)
			continue
		}
		if err != nil {
			log.Printf("[router] apply protection to %s: %v", id, err)
			continue
		}
		hosts := known
		if retry[id] {
			hosts = nil // a failed update rereads every host
			if p.IsPage() {
				// Its first publication may be what failed, with no host to rewrite.
				if _, err := r.syncPage(syncCtx, st, p, nil); err != nil {
					log.Printf("[router] publish page %s: %v", p.Slug, err)
				}
				continue
			}
		}
		if err := r.applyProtectionKnown(syncCtx, p, hosts); err != nil {
			log.Printf("[router] apply protection to %s: %v", p.Slug, err)
		}
	}
	return previous
}

// syncChanges brings the routes of projects that differ between two route
// states up to date. The route store is billed per call, so the cost depends
// on what changed and never on how many projects there are. It returns current,
// except that a project that failed keeps its previous state.
func (r *Router) syncChanges(ctx context.Context, st store.Store, previous, current map[string]string) map[string]string {
	failed := func(id string, err error) {
		log.Printf("[router] reconcile routes of %s: %v", id, err)
		if state, ok := previous[id]; ok {
			current[id] = state
		} else {
			delete(current, id)
		}
	}
	for id, state := range current {
		before, existed := previous[id]
		if existed && before == state {
			continue
		}
		if err := r.syncChanged(ctx, st, id, existed); err != nil {
			failed(id, err)
			continue
		}
		if existed && stateSlug(before) != stateSlug(state) {
			if err := r.pruneOld(ctx, st, stateSlug(before)); err != nil {
				failed(id, err)
			}
		}
	}
	for id, state := range previous {
		if _, ok := current[id]; ok {
			continue
		}
		if err := r.pruneOld(ctx, st, stateSlug(state)); err != nil {
			failed(id, err)
		}
	}
	return current
}

// syncChanged syncs one project that is new, or whose slug or protection
// changed. A new project has no routes to correct until it has an endpoint;
// deployments publish their own.
func (r *Router) syncChanged(ctx context.Context, st store.Store, id string, existed bool) error {
	p, err := st.GetProjectByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && p.DeletedAt != nil {
		return nil // deleted since; the next tick prunes its routes
	}
	if err != nil {
		return err
	}
	if !existed && !p.IsPage() {
		ep, err := r.liveEndpoint(ctx, id)
		if err != nil || ep == nil {
			return err
		}
	}
	labels, err := r.projectLabels(ctx, p)
	if err != nil {
		return err
	}
	known := make(map[string]string, len(labels))
	for _, label := range labels {
		if known[label], err = r.readKey(ctx, label); err != nil {
			return err
		}
	}
	if err := r.applyProtectionKnown(ctx, p, known); err != nil {
		return err
	}
	_, err = r.syncLive(ctx, st, p, known)
	return err
}

// pruneOld removes the live and next routes of a slug its project no longer
// uses. Cleaning up a deleted project removes the rest.
func (r *Router) pruneOld(ctx context.Context, st store.Store, slug string) error {
	for _, label := range []string{slug, models.NextLabel(slug)} {
		value, err := r.readKey(ctx, label)
		if err != nil {
			return err
		}
		if value == "" {
			continue
		}
		if err := r.pruneLabel(ctx, st, label); err != nil {
			return err
		}
	}
	return nil
}

// stateSlug is the slug in a routeState value.
func stateSlug(state string) string {
	slug, _, _ := strings.Cut(state, " ")
	return slug
}

// listRoutes reads the whole route store, a page of up to 50 keys per call.
func (r *Router) listRoutes(ctx context.Context) (map[string]string, error) {
	routes := map[string]string{}
	seen := map[string]bool{}
	var next *string
	for {
		out, err := r.Keys.ListKeys(ctx, &cloudfrontkeyvaluestore.ListKeysInput{KvsARN: aws.String(r.KVSARN), NextToken: next, MaxResults: aws.Int32(50)})
		if err != nil {
			return nil, fmt.Errorf("list route store: %w", err)
		}
		for _, item := range out.Items {
			routes[aws.ToString(item.Key)] = aws.ToString(item.Value)
		}
		if len(routes) > 100000 {
			return nil, errors.New("the route store lists more entries than it can hold")
		}
		next = out.NextToken
		if aws.ToString(next) == "" {
			return routes, nil
		}
		if seen[*next] {
			return nil, errors.New("route listing cursor did not advance")
		}
		seen[*next] = true
	}
}
