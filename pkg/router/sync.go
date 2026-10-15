package router

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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
		if !models.ValidSlug(slug) || !originPattern.MatchString(aws.ToString(entry.Value)) {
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

// Run detects store slug changes without repeatedly calling AWS for unchanged
// projects. Startup backfill and deployment publication handle the initial state.
// A failed reconciliation is retried on the next tick; shutdown cancels work.
func (r *Router) Run(ctx context.Context, st store.Store, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var previous map[string]string
	for {
		projects, err := st.ListProjects(ctx)
		current := make(map[string]string, len(projects))
		for _, project := range projects {
			current[project.ID] = project.Slug
		}
		changed := len(previous) != len(current)
		for id, slug := range current {
			if previous[id] != slug {
				changed = true
			}
		}
		if err == nil && changed {
			syncCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			err = r.Backfill(syncCtx, st)
			cancel()
		}
		if err != nil {
			log.Printf("[router] reconcile routes: %v", err)
		} else {
			previous = current
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
