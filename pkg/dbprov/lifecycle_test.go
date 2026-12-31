package dbprov

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

type fakeManager struct {
	creates, destroys atomic.Int32
	leftover          bool // CreatePreview finds an unrecorded database once
	fail              error
}

func (f *fakeManager) Create(_ context.Context, id string) (*models.DatabaseResource, error) {
	f.creates.Add(1)
	if f.fail != nil {
		return nil, f.fail
	}
	return &models.DatabaseResource{ID: "db_" + id, ProjectID: id, ConnectionURL: "postgres://u:p@h:5432/app2it_" + id}, nil
}

func (f *fakeManager) Destroy(context.Context, string) error {
	f.destroys.Add(1)
	return nil
}

func (f *fakeManager) CreatePreview(_ context.Context, id, branch string) (*models.DatabaseResource, error) {
	f.creates.Add(1)
	if f.leftover {
		return nil, ErrExists
	}
	return &models.DatabaseResource{ID: "db_pv", ProjectID: id, Branch: branch, DBName: "pv", ConnectionURL: "postgres://pv"}, nil
}

func (f *fakeManager) DestroyPreview(context.Context, string, string) error {
	f.destroys.Add(1)
	f.leftover = false
	return nil
}

func newLifecycleStore(t *testing.T) (*store.MemStore, *models.Project) {
	t.Helper()
	st := store.NewMemStore()
	p := &models.Project{ID: "prj_1", Slug: "app"}
	if err := st.CreateProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return st, p
}

func TestEnsureIsIdempotentAndConcurrencySafe(t *testing.T) {
	st, p := newLifecycleStore(t)
	mgr := &fakeManager{}

	var wg sync.WaitGroup
	created := atomic.Int32{}
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, c, err := Ensure(ctx, st, mgr, p)
			if err != nil {
				t.Error(err)
			}
			if c {
				created.Add(1)
			}
		}()
	}
	wg.Wait()
	if mgr.creates.Load() != 1 || created.Load() != 1 {
		t.Fatalf("creates=%d created=%d, want exactly one", mgr.creates.Load(), created.Load())
	}
	got, _ := st.GetProjectByID(ctx, "prj_1")
	if !got.DatabaseEnabled {
		t.Error("project not marked as using a database")
	}
}

func TestEnsureRefusesExistingDatabaseURL(t *testing.T) {
	st, p := newLifecycleStore(t)
	_ = st.SetEnvVar(ctx, &models.EnvVar{ID: "e", ProjectID: p.ID, Key: "DATABASE_URL", Value: "postgres://neon"})
	mgr := &fakeManager{}
	if _, _, err := Ensure(ctx, st, mgr, p); !errors.Is(err, ErrEnvConflict) {
		t.Fatalf("err = %v, want ErrEnvConflict", err)
	}
	if mgr.creates.Load() != 0 {
		t.Fatal("must not provision when DATABASE_URL is already set")
	}
}

func TestRemove(t *testing.T) {
	st, p := newLifecycleStore(t)
	mgr := &fakeManager{}
	if err := Remove(ctx, st, mgr, p); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("remove without a database err = %v", err)
	}
	if _, _, err := Ensure(ctx, st, mgr, p); err != nil {
		t.Fatal(err)
	}
	p, _ = st.GetProjectByID(ctx, "prj_1")
	if err := Remove(ctx, st, mgr, p); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetDatabaseResourceByProject(ctx, "prj_1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("resource not forgotten")
	}
	if got, _ := st.GetProjectByID(ctx, "prj_1"); got.DatabaseEnabled || mgr.destroys.Load() != 1 {
		t.Fatalf("after remove: enabled=%v destroys=%d", got.DatabaseEnabled, mgr.destroys.Load())
	}
}

func TestPreviewDatabaseLifecycle(t *testing.T) {
	st, p := newLifecycleStore(t)
	mgr := &fakeManager{leftover: true}
	db, created, err := EnsurePreview(ctx, st, mgr, p.ID, "feature")
	if err != nil || !created || db.Branch != "feature" || mgr.destroys.Load() != 1 {
		t.Fatalf("over a leftover database: %+v, %v, %v, %d destroyed", db, created, err, mgr.destroys.Load())
	}
	if _, created, err := EnsurePreview(ctx, st, mgr, p.ID, "feature"); err != nil || created || mgr.creates.Load() != 2 {
		t.Fatalf("second push: created %v, %v", created, err)
	}
	// It isn't the project's database.
	if got, _ := st.GetProjectByID(ctx, p.ID); got.DatabaseEnabled {
		t.Error("the project was marked as having a database")
	}
	if err := RemovePreview(ctx, st, nil, p.ID, "feature"); err == nil {
		t.Error("forgot a database it could not drop")
	}
	for range 2 { // the second finds nothing
		if err := RemovePreview(ctx, st, mgr, p.ID, "feature"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GetPreviewDatabase(ctx, p.ID, "feature"); !errors.Is(err, store.ErrNotFound) || mgr.destroys.Load() != 2 {
		t.Fatalf("after removal: %v, %d destroyed", err, mgr.destroys.Load())
	}
	events, _ := st.ListAuditEvents(ctx, 0, 10)
	if len(events) != 2 || events[0].Action != models.AuditDatabaseCreate || events[1].Action != models.AuditDatabaseDelete || events[1].Detail["branch"] != "feature" {
		t.Fatalf("audit = %+v", events)
	}
}
