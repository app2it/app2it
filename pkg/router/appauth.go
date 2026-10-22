package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	kvstypes "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore/types"

	"github.com/appit-platform/appit/pkg/appauth"
)

// Appit-managed authentication seal keys (D86). Like "_key", these names
// are not valid host labels, so they are never routable.
const (
	sealKeyName         = "_authkey"
	previousSealKeyName = "_authkey_prev"
)

type sealKeyCache struct {
	mu   sync.Mutex
	keys appauth.SealKeys
}

func newHexKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (r *Router) readKey(ctx context.Context, name string) (string, error) {
	out, err := r.Keys.GetKey(ctx, &cloudfrontkeyvaluestore.GetKeyInput{KvsARN: aws.String(r.KVSARN), Key: aws.String(name)})
	var missing *kvstypes.ResourceNotFoundException
	if errors.As(err, &missing) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", name, err)
	}
	return aws.ToString(out.Value), nil
}

func (r *Router) putKey(ctx context.Context, name, value string) error {
	return r.mutate(ctx, func(tag *string) error {
		_, err := r.Keys.PutKey(ctx, &cloudfrontkeyvaluestore.PutKeyInput{KvsARN: aws.String(r.KVSARN), IfMatch: tag, Key: aws.String(name), Value: aws.String(value)})
		return err
	})
}

// AppAuthSealKeys returns the edge's seal keys, creating the current key on
// first use. It implements appauth.SealKeySource.
func (r *Router) AppAuthSealKeys(ctx context.Context) (appauth.SealKeys, error) {
	r.sealKeys.mu.Lock()
	defer r.sealKeys.mu.Unlock()
	if r.sealKeys.keys.Current != "" {
		return r.sealKeys.keys, nil
	}
	current, err := r.readKey(ctx, sealKeyName)
	if err != nil {
		return appauth.SealKeys{}, err
	}
	if len(current) != 64 {
		fresh, err := newHexKey()
		if err != nil {
			return appauth.SealKeys{}, err
		}
		err = r.mutate(ctx, func(tag *string) error {
			// Another control plane may have created it meanwhile; keep theirs.
			if existing, err := r.readKey(ctx, sealKeyName); err == nil && len(existing) == 64 {
				return nil
			}
			_, err := r.Keys.PutKey(ctx, &cloudfrontkeyvaluestore.PutKeyInput{KvsARN: aws.String(r.KVSARN), IfMatch: tag, Key: aws.String(sealKeyName), Value: aws.String(fresh)})
			return err
		})
		if err != nil {
			return appauth.SealKeys{}, fmt.Errorf("create app auth seal key: %w", err)
		}
		if current, err = r.readKey(ctx, sealKeyName); err != nil || len(current) != 64 {
			return appauth.SealKeys{}, errors.New("app auth seal key did not become readable")
		}
	}
	previous, err := r.readKey(ctx, previousSealKeyName)
	if err != nil {
		return appauth.SealKeys{}, err
	}
	r.sealKeys.keys = appauth.SealKeys{Current: current, Previous: previous}
	return r.sealKeys.keys, nil
}

// RotateAppAuthSealKey makes a new current key and keeps the old one as
// previous. Every app session sealed before the previous key ends when the
// next rotation drops it; for an immediate, installation-wide end of all
// app sessions, rotate twice.
func (r *Router) RotateAppAuthSealKey(ctx context.Context) (appauth.SealKeys, error) {
	old, err := r.AppAuthSealKeys(ctx)
	if err != nil {
		return appauth.SealKeys{}, err
	}
	fresh, err := newHexKey()
	if err != nil {
		return appauth.SealKeys{}, err
	}
	if err := r.putKey(ctx, previousSealKeyName, old.Current); err != nil {
		return appauth.SealKeys{}, fmt.Errorf("keep previous seal key: %w", err)
	}
	if err := r.putKey(ctx, sealKeyName, fresh); err != nil {
		return appauth.SealKeys{}, fmt.Errorf("store new seal key: %w", err)
	}
	r.sealKeys.mu.Lock()
	r.sealKeys.keys = appauth.SealKeys{Current: fresh, Previous: old.Current}
	keys := r.sealKeys.keys
	r.sealKeys.mu.Unlock()
	return keys, nil
}
