package store

import (
	"context"
	"fmt"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/secrets"
)

// Cipher encrypts values at rest; *secrets.Cipher implements it.
type Cipher interface {
	Encrypt(ctx context.Context, plaintext, aad string) (string, error)
	Decrypt(ctx context.Context, value, aad string) (string, error)
}

// Encrypted wraps a Store so environment variable values and database
// connection URLs are encrypted before they are written and decrypted when
// read. Callers see plaintext; the underlying store
// never does.
type Encrypted struct {
	Store
	cipher Cipher
}

// NewEncrypted returns inner wrapped with c.
func NewEncrypted(inner Store, c Cipher) *Encrypted {
	return &Encrypted{Store: inner, cipher: c}
}

// Each value is bound to its row, so ciphertext copied elsewhere won't decrypt.
func envAAD(projectID, key string) string { return "env:" + projectID + ":" + key }
func dbAAD(projectID string) string       { return "db:" + projectID }
func previewDBAAD(projectID, branch string) string {
	return "previewdb:" + projectID + ":" + branch
}

func (e *Encrypted) SetEnvVar(ctx context.Context, ev *models.EnvVar) error {
	enc, err := e.cipher.Encrypt(ctx, ev.Value, envAAD(ev.ProjectID, ev.Key))
	if err != nil {
		return fmt.Errorf("encrypt %s: %w", ev.Key, err)
	}
	cp := *ev
	cp.Value = enc
	return e.Store.SetEnvVar(ctx, &cp)
}

func (e *Encrypted) GetEnvVarsByProject(ctx context.Context, projectID string) ([]*models.EnvVar, error) {
	vars, err := e.Store.GetEnvVarsByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, v := range vars {
		if v.Value, err = e.cipher.Decrypt(ctx, v.Value, envAAD(projectID, v.Key)); err != nil {
			return nil, fmt.Errorf("decrypt %s: %w", v.Key, err)
		}
	}
	return vars, nil
}

func (e *Encrypted) SaveDatabaseResource(ctx context.Context, db *models.DatabaseResource) error {
	enc, err := e.cipher.Encrypt(ctx, db.ConnectionURL, dbAAD(db.ProjectID))
	if err != nil {
		return fmt.Errorf("encrypt connection URL: %w", err)
	}
	cp := *db
	cp.ConnectionURL = enc
	return e.Store.SaveDatabaseResource(ctx, &cp)
}

func (e *Encrypted) GetDatabaseResourceByProject(ctx context.Context, projectID string) (*models.DatabaseResource, error) {
	db, err := e.Store.GetDatabaseResourceByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if db.ConnectionURL, err = e.cipher.Decrypt(ctx, db.ConnectionURL, dbAAD(projectID)); err != nil {
		return nil, fmt.Errorf("decrypt connection URL: %w", err)
	}
	return db, nil
}

func (e *Encrypted) SavePreviewDatabase(ctx context.Context, db *models.DatabaseResource) error {
	enc, err := e.cipher.Encrypt(ctx, db.ConnectionURL, previewDBAAD(db.ProjectID, db.Branch))
	if err != nil {
		return fmt.Errorf("encrypt connection URL: %w", err)
	}
	cp := *db
	cp.ConnectionURL = enc
	return e.Store.SavePreviewDatabase(ctx, &cp)
}

func (e *Encrypted) GetPreviewDatabase(ctx context.Context, projectID, branch string) (*models.DatabaseResource, error) {
	db, err := e.Store.GetPreviewDatabase(ctx, projectID, branch)
	if err != nil {
		return nil, err
	}
	if db.ConnectionURL, err = e.cipher.Decrypt(ctx, db.ConnectionURL, previewDBAAD(projectID, branch)); err != nil {
		return nil, fmt.Errorf("decrypt connection URL: %w", err)
	}
	return db, nil
}

// ReencryptPlaintext encrypts values written before encryption was enabled.
// It is idempotent and returns how many values it encrypted.
func (e *Encrypted) ReencryptPlaintext(ctx context.Context) (int, error) {
	projects, err := e.Store.ListProjects(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range projects {
		vars, err := e.Store.GetEnvVarsByProject(ctx, p.ID) // raw values
		if err != nil {
			return n, err
		}
		for _, v := range vars {
			if secrets.IsEncrypted(v.Value) {
				continue
			}
			if err := e.SetEnvVar(ctx, v); err != nil {
				return n, err
			}
			n++
		}
		db, err := e.Store.GetDatabaseResourceByProject(ctx, p.ID)
		switch {
		case err == ErrNotFound:
		case err != nil:
			return n, err
		case !secrets.IsEncrypted(db.ConnectionURL):
			if err := e.SaveDatabaseResource(ctx, db); err != nil {
				return n, err
			}
			n++
		}
		previews, err := e.Store.ListPreviewDatabases(ctx, p.ID)
		if err != nil {
			return n, err
		}
		for _, pv := range previews {
			db, err := e.Store.GetPreviewDatabase(ctx, p.ID, pv.Branch) // raw value
			if err == ErrNotFound {
				continue
			}
			if err != nil {
				return n, err
			}
			if secrets.IsEncrypted(db.ConnectionURL) {
				continue
			}
			if err := e.SavePreviewDatabase(ctx, db); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

func appKeyAAD(id string) string { return "appauthkey:" + id }

func (e *Encrypted) CreateAppAuthKey(ctx context.Context, k *models.AppAuthKey) error {
	enc, err := e.cipher.Encrypt(ctx, k.PrivateKey, appKeyAAD(k.ID))
	if err != nil {
		return fmt.Errorf("encrypt app auth key: %w", err)
	}
	cp := *k
	cp.PrivateKey = enc
	return e.Store.CreateAppAuthKey(ctx, &cp)
}

func (e *Encrypted) ListAppAuthKeys(ctx context.Context) ([]*models.AppAuthKey, error) {
	keys, err := e.Store.ListAppAuthKeys(ctx)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if k.PrivateKey, err = e.cipher.Decrypt(ctx, k.PrivateKey, appKeyAAD(k.ID)); err != nil {
			return nil, fmt.Errorf("decrypt app auth key %s: %w", k.ID, err)
		}
	}
	return keys, nil
}
