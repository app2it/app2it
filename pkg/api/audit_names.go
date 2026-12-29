package api

import (
	"context"
	"errors"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// people looks up the email address of the users that audit events name by
// ID, once each. An erased user's says that they were erased.
type people struct {
	store store.Store
	email map[string]string // "" for an ID that isn't a user's
}

func (p *people) name(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	if email, ok := p.email[id]; ok {
		return email, nil
	}
	u, err := p.store.GetUserByID(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if p.email == nil {
		p.email = map[string]string{}
	}
	if err == nil {
		p.email[id] = u.Email
	} else {
		p.email[id] = ""
	}
	return p.email[id], nil
}

// actor returns who did ev: a user's email address, or what acted otherwise.
func (p *people) actor(ctx context.Context, ev *models.AuditEvent) (string, error) {
	email, err := p.name(ctx, ev.ActorID)
	switch {
	case err != nil || email != "":
		return email, err
	case ev.ActorEmail != "":
		return ev.ActorEmail, nil
	}
	return ev.ActorID, nil
}

// auditUserKeys are the detail keys whose value is a user ID.
var auditUserKeys = []string{"user", "from", "to", "subject_id"}

// auditEntries adds the people's email addresses to events for display.
func auditEntries(ctx context.Context, st store.Store, events []*models.AuditEvent) ([]models.AuditEntry, error) {
	p := &people{store: st}
	out := make([]models.AuditEntry, 0, len(events))
	for _, ev := range events {
		entry := models.AuditEntry{AuditEvent: *ev}
		var err error
		if entry.Actor, err = p.actor(ctx, ev); err != nil {
			return nil, err
		}
		var ids []string
		if ev.TargetType == "user" {
			ids = append(ids, ev.TargetID)
		}
		for _, key := range auditUserKeys {
			ids = append(ids, ev.Detail[key])
		}
		for _, id := range ids {
			email, err := p.name(ctx, id)
			if err != nil {
				return nil, err
			}
			if email == "" {
				continue
			}
			if entry.Names == nil {
				entry.Names = map[string]string{}
			}
			entry.Names[id] = email
		}
		out = append(out, entry)
	}
	return out, nil
}
