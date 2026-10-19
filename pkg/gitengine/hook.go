package gitengine

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"

	"github.com/appit-platform/appit/pkg/models"
)

// PushHook runs after a push successfully creates or updates a branch. It is
// the in-process equivalent of a git post-receive hook. The returned message
// is shown to the developer as a "remote:" line.
type PushHook interface {
	OnPush(ctx context.Context, ev models.PushEvent) (string, error)
}

// PushHookFunc adapts a function to the PushHook interface.
type PushHookFunc func(ctx context.Context, ev models.PushEvent) (string, error)

// OnPush calls f(ctx, ev).
func (f PushHookFunc) OnPush(ctx context.Context, ev models.PushEvent) (string, error) {
	return f(ctx, ev)
}

// pushEvents builds one event per branch that was successfully created,
// updated or deleted (deletions remove the branch's preview, D59). Tag updates
// do not notify the control plane.
func (m *Manager) pushEvents(slug, pushedBy string, updates []RefUpdate) ([]models.PushEvent, error) {
	var events []models.PushEvent
	for _, u := range updates {
		if u.Err != nil || !u.Name.IsBranch() {
			continue
		}
		if u.Action() == packp.Delete {
			events = append(events, models.PushEvent{ProjectSlug: slug, Branch: u.Name.Short(), PushedBy: pushedBy, Deleted: true})
			continue
		}
		repo, err := m.Open(slug)
		if err != nil {
			return nil, err
		}
		commit, err := repo.CommitObject(u.New)
		if err != nil {
			return nil, fmt.Errorf("read pushed commit %s: %w", u.New, err)
		}
		events = append(events, models.PushEvent{
			ProjectSlug: slug,
			CommitSHA:   u.New.String(),
			Branch:      u.Name.Short(),
			PushedBy:    pusher(pushedBy, commit),
			Message:     firstLine(commit.Message),
		})
	}
	return events, nil
}

// pusher identifies who pushed: the authenticated user when there is one,
// otherwise (authentication disabled) the commit author.
func pusher(authenticated string, c *object.Commit) string {
	if authenticated != "" {
		return authenticated
	}
	if c.Author.Email != "" {
		return c.Author.Email
	}
	return c.Author.Name
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}
