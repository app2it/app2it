package router

import (
	"context"
	"errors"
	"fmt"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
)

const pagePrefix = "s:"

// pageTarget takes the place of an origin domain in a page's route value. The
// edge function serves <project ID>/live.html from the pages bucket for it.
func pageTarget(projectID string) string { return pagePrefix + projectID }

// PublishPage makes a page's address serve it. Updating a page changes only
// the file, so an address that is already right costs one read. A failure is
// retried by Run.
func (r *Router) PublishPage(ctx context.Context, p *models.Project) error {
	current, err := r.readKey(ctx, p.Slug)
	if err == nil {
		err = r.writePage(ctx, p, current)
	}
	r.setPending(p.ID, err != nil)
	return err
}

// syncPage publishes the address of a page that has a live version, and
// returns its target. known holds route values already read, or is nil.
func (r *Router) syncPage(ctx context.Context, st store.Store, p *models.Project, known map[string]string) (string, error) {
	deps, err := st.ListDeploymentsByProject(ctx, p.ID)
	if err != nil {
		return "", err
	}
	published := false
	for _, d := range deps {
		published = published || d.Status == models.StatusReady
	}
	if !published {
		r.setPending(p.ID, false)
		return "", nil
	}
	if known == nil {
		err = r.PublishPage(ctx, p)
	} else {
		err = r.writePage(ctx, p, known[p.Slug])
		r.setPending(p.ID, err != nil)
	}
	if err != nil {
		return "", err
	}
	if err := st.ReconcileDeploymentURLs(ctx, p.ID, r.HostURL(p.Slug)); err != nil {
		return "", fmt.Errorf("reconcile URLs: %w", err)
	}
	return pageTarget(p.ID), nil
}

// writePage writes a page's route value unless current already is that value.
// As in publish, the sign-in setting is read again after writing, because
// ApplyProtection can't rewrite a host that doesn't exist yet.
func (r *Router) writePage(ctx context.Context, p *models.Project, current string) error {
	if !models.ValidSlug(p.Slug) || !projectIDPattern.MatchString(p.ID) {
		return errors.New("invalid page name or project ID")
	}
	access := deployer.RouteAccess{ProjectID: p.ID}
	for range 3 {
		want, _, err := r.routeValue(ctx, access, pageTarget(p.ID))
		if err != nil {
			return fmt.Errorf("publish page: %w", err)
		}
		if want == current {
			return nil
		}
		if err := r.mutate(ctx, func(tag *string) error {
			value, _, err := r.routeValue(ctx, access, pageTarget(p.ID))
			if err != nil {
				return err
			}
			_, err = r.Keys.PutKey(ctx, &cloudfrontkeyvaluestore.PutKeyInput{KvsARN: aws.String(r.KVSARN), IfMatch: tag, Key: aws.String(p.Slug), Value: aws.String(value)})
			current = value
			return err
		}); err != nil {
			return fmt.Errorf("publish page: %w", err)
		}
	}
	want, _, err := r.routeValue(ctx, access, pageTarget(p.ID))
	if err != nil {
		return fmt.Errorf("publish page: %w", err)
	}
	if want != current {
		return errors.New("publish page: the protection setting kept changing")
	}
	return nil
}
