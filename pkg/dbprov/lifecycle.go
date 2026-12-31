package dbprov

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// EnvKey is the variable apps read their connection URL from.
const EnvKey = "DATABASE_URL"

// ErrEnvConflict means the project already sets DATABASE_URL itself (for
// example to an external database), so app2it won't override it.
var ErrEnvConflict = errors.New("the project already sets DATABASE_URL; remove it with `app2it env unset DATABASE_URL` to use an app2it database")

// Manager creates and removes provisioned databases.
type Manager interface {
	Create(ctx context.Context, projectID string) (*models.DatabaseResource, error)
	Destroy(ctx context.Context, projectID string) error
	CreatePreview(ctx context.Context, projectID, branch string) (*models.DatabaseResource, error)
	DestroyPreview(ctx context.Context, projectID, branch string) error
}

// projectLocks serializes database lifecycle operations per project, so an
// API request and a build can't provision the same project at once.
var projectLocks sync.Map // project ID -> *sync.Mutex

func lockProject(id string) func() {
	m, _ := projectLocks.LoadOrStore(id, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// Ensure returns the project's database, provisioning it on first use. It
// reports whether this call created it.
func Ensure(ctx context.Context, st store.Store, mgr Manager, p *models.Project) (*models.DatabaseResource, bool, error) {
	unlock := lockProject(p.ID)
	defer unlock()

	db, err := st.GetDatabaseResourceByProject(ctx, p.ID)
	switch {
	case err == nil:
		return db, false, nil
	case !errors.Is(err, store.ErrNotFound):
		return nil, false, err
	}

	vars, err := st.GetEnvVarsByProject(ctx, p.ID)
	if err != nil {
		return nil, false, err
	}
	for _, v := range vars {
		if v.Key == EnvKey {
			return nil, false, ErrEnvConflict
		}
	}

	db, err = mgr.Create(ctx, p.ID)
	if err != nil {
		return nil, false, fmt.Errorf("provision database: %w", err)
	}
	if err := st.SaveDatabaseResource(ctx, db); err != nil {
		// Don't leave an orphaned database the store doesn't know about.
		_ = mgr.Destroy(context.Background(), p.ID)
		return nil, false, fmt.Errorf("record database: %w", err)
	}
	updated := *p
	updated.DatabaseEnabled = true
	if err := st.UpdateProject(ctx, &updated); err != nil {
		return nil, false, fmt.Errorf("mark project as using a database: %w", err)
	}
	return db, true, nil
}

// Remove drops the project's database and forgets it. It returns
// store.ErrNotFound if the project has none.
func Remove(ctx context.Context, st store.Store, mgr Manager, p *models.Project) error {
	unlock := lockProject(p.ID)
	defer unlock()

	if _, err := st.GetDatabaseResourceByProject(ctx, p.ID); err != nil {
		return err
	}
	if err := mgr.Destroy(ctx, p.ID); err != nil {
		return fmt.Errorf("drop database: %w", err)
	}
	if err := st.DeleteDatabaseResource(ctx, p.ID); err != nil {
		return fmt.Errorf("forget database: %w", err)
	}
	updated := *p
	updated.DatabaseEnabled = false
	return st.UpdateProject(ctx, &updated)
}
