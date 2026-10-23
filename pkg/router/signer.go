package router

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	kvstypes "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore/types"

	"github.com/appit-platform/appit/pkg/appauth"
	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/models"
)

// Private hosts (D59). The edge function (edge.js) checks the same tokens.
const (
	// signingKeyName holds the HMAC key in the route store. It is not a valid
	// host label, so it is never routable.
	signingKeyName = "_key"
	// PreviewCookie carries a token for one private host.
	PreviewCookie = "__Host-appit-preview"
	// MaxLinkTTL bounds how long a shared link stays valid.
	MaxLinkTTL = 7 * 24 * time.Hour
	// DefaultLinkTTL is the validity of `appit preview url` links.
	DefaultLinkTTL = 24 * time.Hour
)

// keyCache holds the signing key once read or created.
type keyCache struct {
	mu  sync.Mutex
	key string
}

// signingKey returns the route store's signing key, creating one on first use.
func (r *Router) signingKey(ctx context.Context) (string, error) {
	r.keys.mu.Lock()
	defer r.keys.mu.Unlock()
	if r.keys.key != "" {
		return r.keys.key, nil
	}
	for attempt := 0; attempt < 3; attempt++ {
		out, err := r.Keys.GetKey(ctx, &cloudfrontkeyvaluestore.GetKeyInput{KvsARN: aws.String(r.KVSARN), Key: aws.String(signingKeyName)})
		if err == nil && len(aws.ToString(out.Value)) == 64 {
			r.keys.key = aws.ToString(out.Value)
			return r.keys.key, nil
		}
		var missing *kvstypes.ResourceNotFoundException
		if err != nil && !errors.As(err, &missing) {
			return "", fmt.Errorf("read preview signing key: %w", err)
		}
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		fresh := hex.EncodeToString(raw)
		err = r.mutate(ctx, func(tag *string) error {
			// Another control plane may have created it meanwhile; keep theirs.
			if out, err := r.Keys.GetKey(ctx, &cloudfrontkeyvaluestore.GetKeyInput{KvsARN: aws.String(r.KVSARN), Key: aws.String(signingKeyName)}); err == nil && aws.ToString(out.Value) != "" {
				return nil
			}
			_, err := r.Keys.PutKey(ctx, &cloudfrontkeyvaluestore.PutKeyInput{KvsARN: aws.String(r.KVSARN), IfMatch: tag, Key: aws.String(signingKeyName), Value: aws.String(fresh)})
			return err
		})
		if err != nil {
			return "", fmt.Errorf("create preview signing key: %w", err)
		}
	}
	return "", errors.New("preview signing key did not become readable")
}

// Token signs access to the private host label until now+ttl.
func (r *Router) Token(ctx context.Context, label string, ttl time.Duration) (string, error) {
	if !models.ValidSlug(label) || ttl <= 0 || ttl > MaxLinkTTL {
		return "", errors.New("invalid preview label or link lifetime")
	}
	key, err := r.signingKey(ctx)
	if err != nil {
		return "", err
	}
	return signToken(key, label, time.Now().Add(ttl).Unix()), nil
}

// SignedURL is a link that opens path on the private host label.
func (r *Router) SignedURL(ctx context.Context, label, path string, ttl time.Duration) (string, error) {
	token, err := r.Token(ctx, label, ttl)
	if err != nil {
		return "", err
	}
	if path == "" || path[0] != '/' {
		path = "/"
	}
	return "https://" + label + "." + r.Domain + "/_appit/auth?t=" + token + "&next=" + url.QueryEscape(path), nil
}

// ProbeCookie returns a short-lived Cookie header value for the deployer's
// first-request probe of label: an appit probe token when the project uses
// appit sign-in (D86), a preview token for a private host, otherwise "".
func (r *Router) ProbeCookie(ctx context.Context, label string, access deployer.RouteAccess) (string, error) {
	// This reads protection separately from Publish; a change in between only
	// affects the probe's timing (a 401 or 302 is not treated as unhealthy).
	protected, err := r.protected(ctx, access.ProjectID)
	if err != nil {
		return "", err
	}
	if protected {
		keys, err := r.AppAuthSealKeys(ctx)
		if err != nil {
			return "", err
		}
		host := label + "." + r.Domain
		return appauth.ProbeCookieName + "=" + appauth.ProbeToken(keys, host, time.Now().Add(appauth.ProbeTokenTTL)), nil
	}
	if !access.Private {
		return "", nil
	}
	token, err := r.Token(ctx, label, 5*time.Minute)
	if err != nil {
		return "", err
	}
	return PreviewCookie + "=" + token, nil
}

// signToken is "<expiry>.<hex HMAC-SHA256(key, label.expiry)>", as edge.js
// verifies it (the key is used as its hex text).
func signToken(key, label string, expiry int64) string {
	exp := strconv.FormatInt(expiry, 10)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(label + "." + exp))
	return exp + "." + hex.EncodeToString(mac.Sum(nil))
}

// HostURL is the public address of a host label.
func (r *Router) HostURL(label string) string { return "https://" + label + "." + r.Domain }
