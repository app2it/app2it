package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

func TestMemStoreExpireUserSessions(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	for _, u := range []*models.User{
		{ID: "usr_1", Email: "one@example.com", Name: "One"},
		{ID: "usr_2", Email: "two@example.com", Name: "Two"},
	} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	idle := time.Hour
	activity := now
	for _, sess := range []*models.Session{
		{ID: "ses_1", UserID: "usr_1", TokenHash: "hash_1", CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour), LastActivityAt: &activity},
		{ID: "ses_2", UserID: "usr_2", TokenHash: "hash_2", CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour), LastActivityAt: &activity},
	} {
		if err := st.CreateSession(ctx, sess); err != nil {
			t.Fatal(err)
		}
	}
	at := now.Add(time.Minute)
	if _, err := st.ExpireUserSessions("usr_1", "neither", at, idle); err == nil {
		t.Fatal("unknown mode succeeded")
	}
	if _, err := st.ExpireUserSessions("missing", "idle", at, idle); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing user: %v", err)
	}
	n, err := st.ExpireUserSessions("usr_1", "idle", at, idle)
	if err != nil || n != 1 {
		t.Fatalf("expire idle: n=%d err=%v", n, err)
	}
	if _, err := st.GetActiveSession(ctx, "hash_1", at, idle); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("idle session still active: %v", err)
	}
	kept, err := st.GetSessionByHash(ctx, "hash_1")
	if err != nil || !kept.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("idle expiry changed the absolute deadline: %+v %v", kept, err)
	}
	if _, err := st.GetActiveSession(ctx, "hash_2", at, idle); err != nil {
		t.Fatalf("other user expired: %v", err)
	}

	absoluteAt := time.Now().UTC()
	n, err = st.ExpireUserSessions("usr_2", "absolute", absoluteAt, idle)
	if err != nil || n != 1 {
		t.Fatalf("expire absolute: n=%d err=%v", n, err)
	}
	if _, err := st.GetActiveSession(ctx, "hash_2", absoluteAt, idle); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("absolute session still active: %v", err)
	}
	if _, err := st.GetSessionByHash(ctx, "hash_2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("absolute session still readable: %v", err)
	}
}
