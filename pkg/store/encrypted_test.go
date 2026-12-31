package store_test

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/secrets"
	"github.com/app2it/app2it/pkg/store"
	"github.com/app2it/app2it/pkg/store/storetest"
)

func testCipher(t *testing.T) *secrets.Cipher {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	w, err := secrets.NewLocalKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return secrets.New(w)
}

// The encrypting wrapper must behave exactly like the stores it wraps.
func TestEncryptedMemStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return store.NewEncrypted(store.NewMemStore(), testCipher(t)) })
}

func TestEncryptedPostgres(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return store.NewEncrypted(newPostgres(t), testCipher(t)) })
}

func TestEncryptedNeverStoresPlaintext(t *testing.T) {
	ctx := context.Background()
	inner := store.NewMemStore()
	s := store.NewEncrypted(inner, testCipher(t))
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "app"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEnvVar(ctx, &models.EnvVar{ID: "ev_1", ProjectID: "prj_1", Key: "STRIPE_KEY", Value: "sk_live_123", IsSecret: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDatabaseResource(ctx, &models.DatabaseResource{ID: "db_1", ProjectID: "prj_1", ConnectionURL: "postgres://u:hunter2@h/d"}); err != nil {
		t.Fatal(err)
	}

	raw, _ := inner.GetEnvVarsByProject(ctx, "prj_1")
	rawDB, _ := inner.GetDatabaseResourceByProject(ctx, "prj_1")
	if !secrets.IsEncrypted(raw[0].Value) || strings.Contains(raw[0].Value, "sk_live") {
		t.Fatalf("env value stored as %q", raw[0].Value)
	}
	if !secrets.IsEncrypted(rawDB.ConnectionURL) || strings.Contains(rawDB.ConnectionURL, "hunter2") {
		t.Fatalf("connection URL stored as %q", rawDB.ConnectionURL)
	}

	vars, _ := s.GetEnvVarsByProject(ctx, "prj_1")
	db, _ := s.GetDatabaseResourceByProject(ctx, "prj_1")
	if vars[0].Value != "sk_live_123" || db.ConnectionURL != "postgres://u:hunter2@h/d" {
		t.Fatalf("decrypted values: %q %q", vars[0].Value, db.ConnectionURL)
	}
}

func TestReencryptPlaintext(t *testing.T) {
	ctx := context.Background()
	inner := store.NewMemStore()
	for _, id := range []string{"prj_1", "prj_2"} {
		if err := inner.CreateProject(ctx, &models.Project{ID: id, Slug: "s" + id}); err != nil {
			t.Fatal(err)
		}
	}
	// Written before encryption was enabled.
	_ = inner.SetEnvVar(ctx, &models.EnvVar{ID: "ev_1", ProjectID: "prj_1", Key: "A", Value: "plain-a"})
	_ = inner.SetEnvVar(ctx, &models.EnvVar{ID: "ev_2", ProjectID: "prj_2", Key: "B", Value: "plain-b", IsSecret: true})
	_ = inner.SaveDatabaseResource(ctx, &models.DatabaseResource{ID: "db_1", ProjectID: "prj_2", ConnectionURL: "postgres://plain"})

	s := store.NewEncrypted(inner, testCipher(t))
	// Legacy plaintext is readable before migration.
	if vars, err := s.GetEnvVarsByProject(ctx, "prj_1"); err != nil || vars[0].Value != "plain-a" {
		t.Fatalf("legacy read: %+v, %v", vars, err)
	}

	n, err := s.ReencryptPlaintext(ctx)
	if err != nil || n != 3 {
		t.Fatalf("reencrypted %d, %v; want 3", n, err)
	}
	if n, _ := s.ReencryptPlaintext(ctx); n != 0 {
		t.Fatalf("second run reencrypted %d, want 0", n)
	}
	raw, _ := inner.GetEnvVarsByProject(ctx, "prj_2")
	if !secrets.IsEncrypted(raw[0].Value) || !raw[0].IsSecret {
		t.Fatalf("after migration raw = %+v", raw[0])
	}
	if vars, _ := s.GetEnvVarsByProject(ctx, "prj_2"); vars[0].Value != "plain-b" {
		t.Fatalf("migrated value = %q", vars[0].Value)
	}
	if db, _ := s.GetDatabaseResourceByProject(ctx, "prj_2"); db.ConnectionURL != "postgres://plain" {
		t.Fatalf("migrated URL = %q", db.ConnectionURL)
	}
}

func TestEncryptedAppAuthKeys(t *testing.T) {
	inner := store.NewMemStore()
	e := store.NewEncrypted(inner, testCipher(t))
	ctx := context.Background()
	at := time.Now()
	if err := e.CreateAppAuthKey(ctx, &models.AppAuthKey{ID: "ak_1", PrivateKey: "-----BEGIN PRIVATE KEY-----x", CreatedAt: at, ActiveFrom: at}); err != nil {
		t.Fatal(err)
	}
	raw, _ := inner.ListAppAuthKeys(ctx)
	if len(raw) != 1 || strings.Contains(raw[0].PrivateKey, "PRIVATE KEY") {
		t.Fatalf("stored key is not encrypted: %+v", raw)
	}
	keys, err := e.ListAppAuthKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].PrivateKey != "-----BEGIN PRIVATE KEY-----x" {
		t.Fatalf("decrypted keys: %+v, %v", keys, err)
	}
}

func TestPreviewDatabaseURLIsBoundToItsBranch(t *testing.T) {
	ctx := context.Background()
	inner := store.NewMemStore()
	s := store.NewEncrypted(inner, testCipher(t))
	if err := s.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "app"}); err != nil {
		t.Fatal(err)
	}
	db := &models.DatabaseResource{ID: "db_1", ProjectID: "prj_1", Branch: "a", ConnectionURL: "postgres://u:hunter2@h/d"}
	if err := s.SavePreviewDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	raw, _ := inner.GetPreviewDatabase(ctx, "prj_1", "a")
	if strings.Contains(raw.ConnectionURL, "hunter2") {
		t.Fatal("stored in plain text")
	}
	if got, err := s.GetPreviewDatabase(ctx, "prj_1", "a"); err != nil || got.ConnectionURL != db.ConnectionURL {
		t.Fatalf("get = %+v, %v", got, err)
	}
	raw.Branch = "b"
	if err := inner.SavePreviewDatabase(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPreviewDatabase(ctx, "prj_1", "b"); err == nil {
		t.Fatal("another branch's row decrypted")
	}
	// A URL stored before encryption was turned on gets encrypted.
	plain := *db
	plain.Branch = "c"
	_ = inner.SavePreviewDatabase(ctx, &plain)
	_ = inner.DeletePreviewDatabase(ctx, "prj_1", "b")
	if n, err := s.ReencryptPlaintext(ctx); err != nil || n != 1 {
		t.Fatalf("encrypted %d, %v", n, err)
	}
	if got, err := s.GetPreviewDatabase(ctx, "prj_1", "c"); err != nil || got.ConnectionURL != db.ConnectionURL {
		t.Fatalf("after encrypting: %+v, %v", got, err)
	}
}
