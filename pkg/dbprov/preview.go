package dbprov

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// EnsurePreview returns the branch preview's own database, creating an empty
// one on first use. It reports whether this call created it.
func EnsurePreview(ctx context.Context, st store.Store, mgr Manager, projectID, branch string) (*models.DatabaseResource, bool, error) {
	unlock := lockProject(projectID)
	defer unlock()

	db, err := st.GetPreviewDatabase(ctx, projectID, branch)
	if err == nil {
		return db, false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, false, err
	}
	db, err = mgr.CreatePreview(ctx, projectID, branch)
	if errors.Is(err, ErrExists) {
		// Left by a run that stopped before recording it. No release has its
		// password, so nothing uses it.
		if err := mgr.DestroyPreview(ctx, projectID, branch); err != nil {
			return nil, false, fmt.Errorf("drop an unfinished preview database: %w", err)
		}
		db, err = mgr.CreatePreview(ctx, projectID, branch)
	}
	if err != nil {
		return nil, false, fmt.Errorf("create the preview's database: %w", err)
	}
	if err := st.SavePreviewDatabase(ctx, db); err != nil {
		if dropErr := mgr.DestroyPreview(context.WithoutCancel(ctx), projectID, branch); dropErr != nil {
			log.Printf("[dbprov] drop unrecorded preview database of %s: %v", projectID, dropErr)
		}
		return nil, false, fmt.Errorf("record the preview's database: %w", err)
	}
	auditPreview(ctx, st, models.AuditDatabaseCreate, projectID, branch, db.DBName)
	return db, true, nil
}

// RemovePreview drops the branch preview's own database and forgets it. It
// succeeds if there is none.
func RemovePreview(ctx context.Context, st store.Store, mgr Manager, projectID, branch string) error {
	unlock := lockProject(projectID)
	defer unlock()

	db, err := st.GetPreviewDatabase(ctx, projectID, branch)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if mgr == nil {
		return errors.New("this app2it server has no database provisioner configured")
	}
	if err := mgr.DestroyPreview(ctx, projectID, branch); err != nil {
		return fmt.Errorf("drop the preview's database: %w", err)
	}
	if err := st.DeletePreviewDatabase(ctx, projectID, branch); err != nil {
		return fmt.Errorf("forget the preview's database: %w", err)
	}
	auditPreview(ctx, st, models.AuditDatabaseDelete, projectID, branch, db.DBName)
	return nil
}

func auditPreview(ctx context.Context, st store.Store, action, projectID, branch, database string) {
	ev := &models.AuditEvent{ID: ids.New("aud"), ActorID: "app2it", Action: action, TargetType: "project", TargetID: projectID,
		Detail: map[string]string{"branch": branch, "database": database}}
	if err := st.AppendAuditEvent(context.WithoutCancel(ctx), ev); err != nil {
		log.Printf("[dbprov] ERROR: audit %s of %s: %v", action, projectID, err)
	}
}
