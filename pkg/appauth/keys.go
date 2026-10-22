package appauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/appit-platform/appit/internal/ids"
	"github.com/appit-platform/appit/pkg/models"
)

const (
	// KeyPublishLead is how long a new key is published before it signs.
	KeyPublishLead = 24 * time.Hour
	// KeyRetention is how long a key stays published after its last use.
	KeyRetention = TokenLifetime
)

// KeyStore is the part of store.Store the key ring uses.
type KeyStore interface {
	CreateAppAuthKey(ctx context.Context, k *models.AppAuthKey) error
	ListAppAuthKeys(ctx context.Context) ([]*models.AppAuthKey, error)
	DeleteAppAuthKey(ctx context.Context, id string) error
	AppendAuditEvent(ctx context.Context, ev *models.AuditEvent) error
}

// KeyRing manages the ES256 token-signing keys.
type KeyRing struct {
	st     KeyStore
	now    func() time.Time
	mu     sync.Mutex
	parsed map[string]*ecdsa.PrivateKey // by key ID
}

func NewKeyRing(st KeyStore) *KeyRing {
	return &KeyRing{st: st, now: time.Now, parsed: map[string]*ecdsa.PrivateKey{}}
}

func (k *KeyRing) newKey(ctx context.Context, activeFrom time.Time) (*models.AppAuthKey, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	key := &models.AppAuthKey{ID: ids.New("ak"), PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		CreatedAt: k.now().UTC(), ActiveFrom: activeFrom.UTC()}
	if err := k.st.CreateAppAuthKey(ctx, key); err != nil {
		return nil, fmt.Errorf("store app auth key: %w", err)
	}
	return key, nil
}

func (k *KeyRing) private(key *models.AppAuthKey) (*ecdsa.PrivateKey, error) {
	if p, ok := k.parsed[key.ID]; ok {
		return p, nil
	}
	block, _ := pem.Decode([]byte(key.PrivateKey))
	if block == nil {
		return nil, fmt.Errorf("app auth key %s is not PEM", key.ID)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("app auth key %s: %w", key.ID, err)
	}
	p, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("app auth key %s is not ECDSA", key.ID)
	}
	k.parsed[key.ID] = p
	return p, nil
}

// Ensure creates the first key, active immediately, when there is none.
func (k *KeyRing) Ensure(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, err := k.st.ListAppAuthKeys(ctx)
	if err != nil || len(keys) > 0 {
		return err
	}
	_, err = k.newKey(ctx, k.now())
	return err
}

// current returns the newest key whose ActiveFrom has passed; k.mu held.
func (k *KeyRing) current(keys []*models.AppAuthKey) *models.AppAuthKey {
	var best *models.AppAuthKey
	for _, key := range keys {
		if !key.ActiveFrom.After(k.now()) && (best == nil || key.ActiveFrom.After(best.ActiveFrom)) {
			best = key
		}
	}
	return best
}

// Signer returns a signer for the current key.
func (k *KeyRing) Signer(ctx context.Context) (*Signer, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, err := k.st.ListAppAuthKeys(ctx)
	if err != nil {
		return nil, err
	}
	key := k.current(keys)
	if key == nil {
		return nil, errors.New("no active app auth signing key")
	}
	priv, err := k.private(key)
	if err != nil {
		return nil, err
	}
	return &Signer{key: priv, kid: key.ID}, nil
}

// Rotate adds a key that signs after KeyPublishLead. With emergency set,
// the new key signs at once and every other key is deleted, so tokens
// signed by them stop verifying once apps refresh the JWKS.
func (k *KeyRing) Rotate(ctx context.Context, emergency bool) (*models.AppAuthKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	activeFrom := k.now().Add(KeyPublishLead)
	if emergency {
		activeFrom = k.now()
	}
	key, err := k.newKey(ctx, activeFrom)
	if err != nil {
		return nil, err
	}
	if emergency {
		keys, err := k.st.ListAppAuthKeys(ctx)
		if err != nil {
			return nil, err
		}
		for _, old := range keys {
			if old.ID != key.ID {
				if err := k.st.DeleteAppAuthKey(ctx, old.ID); err != nil {
					return nil, err
				}
				delete(k.parsed, old.ID)
			}
		}
	}
	ev := &models.AuditEvent{ID: ids.New("aud"), ActorEmail: "appit", Action: models.AuditAppKeyRotate, TargetType: "app_auth_key",
		TargetID: key.ID, Detail: map[string]string{"emergency": strconv.FormatBool(emergency), "active_from": key.ActiveFrom.Format(time.RFC3339)}}
	if err := k.st.AppendAuditEvent(ctx, ev); err != nil {
		return nil, fmt.Errorf("audit key rotation: %w", err)
	}
	return key, nil
}

// Prune deletes keys whose successor has been active for longer than
// KeyRetention, so no unexpired token can name them.
func (k *KeyRing) Prune(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, err := k.st.ListAppAuthKeys(ctx)
	if err != nil {
		return err
	}
	cur := k.current(keys)
	if cur == nil {
		return nil
	}
	for _, key := range keys {
		// A key older than the current one stopped signing when cur became
		// active (or earlier).
		if key.ID != cur.ID && key.ActiveFrom.Before(cur.ActiveFrom) && k.now().After(cur.ActiveFrom.Add(KeyRetention)) {
			if err := k.st.DeleteAppAuthKey(ctx, key.ID); err != nil {
				return err
			}
			delete(k.parsed, key.ID)
		}
	}
	return nil
}

// JWKS returns the public half of every stored key.
func (k *KeyRing) JWKS(ctx context.Context) (jose.JSONWebKeySet, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, err := k.st.ListAppAuthKeys(ctx)
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{}}
	for _, key := range keys {
		priv, err := k.private(key)
		if err != nil {
			return jose.JSONWebKeySet{}, err
		}
		set.Keys = append(set.Keys, jose.JSONWebKey{Key: &priv.PublicKey, KeyID: key.ID, Algorithm: string(jose.ES256), Use: "sig"})
	}
	return set, nil
}
