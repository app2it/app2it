package router

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	kvstypes "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore/types"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	types "github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
)

// prune removes old slug aliases only after all current project routes publish.
// Every deletion rechecks the current store owner and uses the global ETag read
// before that check, so a concurrent publication forces a retry, not a deletion.
func (r *Router) prune(ctx context.Context, st store.Store, desired ...map[string]string) error {
	var entries []kvstypes.ListKeysResponseListItem
	var token *string
	seen := map[string]bool{}
	for {
		page, err := r.Keys.ListKeys(ctx, &cloudfrontkeyvaluestore.ListKeysInput{KvsARN: aws.String(r.KVSARN), MaxResults: aws.Int32(50), NextToken: token})
		if err != nil {
			return fmt.Errorf("list routes: %w", err)
		}
		entries = append(entries, page.Items...)
		if len(entries) > 100000 {
			return errors.New("route reconciliation exceeds store entry limit")
		}
		token = page.NextToken
		if aws.ToString(token) == "" {
			break
		}
		if seen[*token] {
			return errors.New("route listing cursor did not advance")
		}
		seen[*token] = true
	}
	for _, entry := range entries {
		slug := aws.ToString(entry.Key)
		if len(desired) > 0 && desired[0][slug] == aws.ToString(entry.Value) {
			continue
		}
		if !models.ValidSlug(slug) {
			continue
		}
		if id, ok := protectedRoute(aws.ToString(entry.Value)); ok {
			if len(desired) > 0 {
				if _, ok := desired[0][slug]; ok {
					continue
				}
			}
			if err := r.pruneProtected(ctx, st, slug, id); err != nil {
				return fmt.Errorf("reconcile route %s: %w", slug, err)
			}
			continue
		}
		if !originPattern.MatchString(aws.ToString(entry.Value)) {
			continue
		}
		err := r.mutate(ctx, func(tag *string) error {
			current, err := r.Keys.GetKey(ctx, &cloudfrontkeyvaluestore.GetKeyInput{KvsARN: aws.String(r.KVSARN), Key: aws.String(slug)})
			var missingKey *kvstypes.ResourceNotFoundException
			if errors.As(err, &missingKey) {
				return nil
			}
			if err != nil {
				return err
			}
			project, err := st.GetProjectBySlug(ctx, slug)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if project != nil {
				endpoint, err := r.Functions.GetWebFunctionEndpoint(ctx, &lambdaweb.GetWebFunctionEndpointInput{FunctionName: aws.String(deployer.FunctionName(project.ID)), EndpointName: aws.String(deployer.DefaultEndpointName)})
				var missingFunction *types.ResourceNotFoundException
				if err != nil && !errors.As(err, &missingFunction) {
					return err
				}
				if endpoint != nil && aws.ToString(endpoint.DomainName) == aws.ToString(current.Value) {
					return nil
				}
			}
			_, err = r.Keys.DeleteKey(ctx, &cloudfrontkeyvaluestore.DeleteKeyInput{KvsARN: aws.String(r.KVSARN), Key: aws.String(slug), IfMatch: tag})
			return err
		})
		if err != nil {
			return fmt.Errorf("reconcile route %s: %w", slug, err)
		}
	}
	return nil
}

// protectedRoute returns the project ID of an "a:<project ID>:<domain>"
// route value with a valid origin domain.
func protectedRoute(value string) (string, bool) {
	rest, ok := strings.CutPrefix(value, "a:")
	if !ok {
		return "", false
	}
	id, domain, _ := strings.Cut(rest, ":")
	return id, projectIDPattern.MatchString(id) && originPattern.MatchString(domain)
}

// pruneProtected deletes a protected route whose label is no longer a host
// of its project (its live slug, next host or a preview): an old slug, or a
// teardown that failed to remove it. It rechecks under the store ETag.
func (r *Router) pruneProtected(ctx context.Context, st store.Store, label, id string) error {
	return r.mutate(ctx, func(tag *string) error {
		current, err := r.readKey(ctx, label)
		if err != nil {
			return err
		}
		if now, ok := protectedRoute(current); !ok || now != id {
			return nil // removed or rewritten since the listing
		}
		project, err := st.GetProjectByID(ctx, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if project != nil {
			if label == project.Slug || label == models.NextLabel(project.Slug) {
				return nil
			}
			previews, err := st.ListPreviews(ctx, id)
			if err != nil {
				return err
			}
			for _, pv := range previews {
				if pv.Label == label {
					return nil
				}
			}
		}
		_, err = r.Keys.DeleteKey(ctx, &cloudfrontkeyvaluestore.DeleteKeyInput{KvsARN: aws.String(r.KVSARN), Key: aws.String(label), IfMatch: tag})
		return err
	})
}

// sweepEvery is how many Run ticks pass between drift sweeps, which
// rewrite the drifted hosts of every protected project (hourly at the
// default 30-second interval). A setting change is applied at once by
// ApplyProtection; the sweep only undoes changes made outside app2it, and
// each one lists the whole route store, which AWS bills per call.
const sweepEvery = 120

// Run detects slug and protection changes without repeatedly calling AWS for
// unchanged projects. Startup backfill and deployment publication handle the initial state.
// A failed reconciliation is retried on the next tick; shutdown cancels work.
func (r *Router) Run(ctx context.Context, st store.Store, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var previous map[string]string
	for tick := 1; ; tick++ {
		previous = r.reconcile(ctx, st, previous, tick%sweepEvery == 0)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reconcile is one Run tick. It backfills when the route state differs from
// previous, retries projects whose protection update failed and, when sweep
// is set, rewrites every protected project's hosts to undo drift. It returns
// the route state to compare against next time; after a failed backfill
// that is previous, so the backfill is retried.
func (r *Router) reconcile(ctx context.Context, st store.Store, previous map[string]string, sweep bool) map[string]string {
	syncCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	current, err := routeState(syncCtx, st)
	changed := len(previous) != len(current)
	for id, slug := range current {
		if previous[id] != slug {
			changed = true
		}
	}
	if err == nil && changed {
		err = r.Backfill(syncCtx, st)
	}
	if err != nil {
		log.Printf("[router] reconcile routes: %v", err)
	} else {
		previous = current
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
		}
		if err := r.applyProtectionKnown(syncCtx, p, hosts); err != nil {
			log.Printf("[router] apply protection to %s: %v", p.Slug, err)
		}
	}
	return previous
}

// listRoutes reads the whole route store, a page of up to 50 keys per call.
func (r *Router) listRoutes(ctx context.Context) (map[string]string, error) {
	routes := map[string]string{}
	var next *string
	for {
		out, err := r.Keys.ListKeys(ctx, &cloudfrontkeyvaluestore.ListKeysInput{KvsARN: aws.String(r.KVSARN), NextToken: next, MaxResults: aws.Int32(50)})
		if err != nil {
			return nil, fmt.Errorf("list route store: %w", err)
		}
		for _, item := range out.Items {
			routes[aws.ToString(item.Key)] = aws.ToString(item.Value)
		}
		if aws.ToString(out.NextToken) == "" {
			return routes, nil
		}
		next = out.NextToken
	}
}
