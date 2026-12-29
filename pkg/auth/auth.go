package auth

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/mail"
	"strings"
	"time"

	"github.com/app2it/app2it/internal/ids"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

var (
	// ErrInvalidToken is returned for unknown, revoked, or malformed tokens.
	ErrInvalidToken = errors.New("invalid token")
	// ErrUserDisabled is returned for a valid token of a disabled (or
	// deleted) user. It wraps ErrInvalidToken, so callers that only check
	// for ErrInvalidToken deny access too.
	ErrUserDisabled = fmt.Errorf("%w: account disabled", ErrInvalidToken)
	// ErrInvalidEmail is returned for syntactically invalid email addresses.
	ErrInvalidEmail = errors.New("invalid email address")
)

// touchInterval limits how often a token's LastUsedAt is written, so
// authenticating does not cost a database write on every request.
const touchInterval = time.Minute

// Authenticate resolves a token to its user.
func Authenticate(ctx context.Context, st store.Store, token string) (*models.User, *models.APIToken, error) {
	if !HasTokenPrefix(token) {
		return nil, nil, ErrInvalidToken
	}
	tok, err := st.GetAPITokenByHash(ctx, HashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, fmt.Errorf("look up token: %w", err)
	}
	if tok.ExpiresAt != nil && !time.Now().Before(*tok.ExpiresAt) {
		return nil, nil, ErrInvalidToken
	}
	user, err := st.GetUserByID(ctx, tok.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, fmt.Errorf("look up token owner: %w", err)
	}
	if !user.Active() {
		return nil, nil, ErrUserDisabled
	}

	now := time.Now()
	if tok.LastUsedAt == nil || now.Sub(*tok.LastUsedAt) > touchInterval {
		if err := st.TouchAPIToken(ctx, tok.ID, now); err != nil {
			log.Printf("[auth] record use of token %s: %v", tok.ID, err)
		}
	}
	return user, tok, nil
}

// IssueToken creates a new token for userID and returns its plaintext, which
// is never stored and cannot be retrieved again.
func IssueToken(ctx context.Context, st store.Store, userID, name string) (string, *models.APIToken, error) {
	plaintext := NewToken()
	tok, err := saveToken(ctx, st, userID, name, plaintext)
	return plaintext, tok, err
}

// IssueExpiringToken is IssueToken for a token that stops working after ttl
// (single sign-on).
func IssueExpiringToken(ctx context.Context, st store.Store, userID, name string, ttl time.Duration) (string, *models.APIToken, error) {
	plaintext, tok := NewTokenRecord(userID, name)
	expires := time.Now().Add(ttl).UTC().Truncate(time.Microsecond)
	tok.ExpiresAt = &expires
	if err := st.CreateAPIToken(ctx, tok); err != nil {
		return "", nil, fmt.Errorf("save token: %w", err)
	}
	return plaintext, tok, nil
}

// NewTokenRecord returns a new token and its unsaved record, for callers
// that store it themselves (store.ReplaceUserTokens).
func NewTokenRecord(userID, name string) (string, *models.APIToken) {
	plaintext := NewToken()
	return plaintext, tokenRecord(userID, name, plaintext)
}

func tokenRecord(userID, name, plaintext string) *models.APIToken {
	return &models.APIToken{
		ID:        ids.New("tok"),
		UserID:    userID,
		Name:      name,
		Prefix:    DisplayPrefix(plaintext),
		TokenHash: HashToken(plaintext),
	}
}

func saveToken(ctx context.Context, st store.Store, userID, name, plaintext string) (*models.APIToken, error) {
	tok := tokenRecord(userID, name, plaintext)
	if err := st.CreateAPIToken(ctx, tok); err != nil {
		return nil, fmt.Errorf("save token: %w", err)
	}
	return tok, nil
}

// NormalizeEmail trims and lowercases an address after checking its syntax.
func NormalizeEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", fmt.Errorf("%w %q", ErrInvalidEmail, email)
	}
	return email, nil
}

// CreateUser creates a user and issues their first token. It returns
// store.ErrAlreadyExists when the email is taken.
func CreateUser(ctx context.Context, st store.Store, email, name string, admin bool) (*models.User, string, error) {
	return CreateUserUntil(ctx, st, email, name, admin, nil)
}

// CreateUserUntil is CreateUser with a first token that stops working at
// expires, or never when nil.
func CreateUserUntil(ctx context.Context, st store.Store, email, name string, admin bool, expires *time.Time) (*models.User, string, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return nil, "", err
	}
	u := &models.User{ID: ids.New("usr"), Email: email, Name: strings.TrimSpace(name), IsAdmin: admin}
	if err := st.CreateUser(ctx, u); err != nil {
		return nil, "", err
	}
	token, tok := NewTokenRecord(u.ID, "initial")
	tok.ExpiresAt = expires
	if err := st.CreateAPIToken(ctx, tok); err != nil {
		return nil, "", fmt.Errorf("save token: %w", err)
	}
	return u, token, nil
}

// Bootstrap creates the first admin with an operator-chosen token when the
// store has no users. Both values must be set together. It reports whether
// an admin was created; once any user exists it does nothing.
func Bootstrap(ctx context.Context, st store.Store, email, token string) (bool, error) {
	if email == "" && token == "" {
		return false, nil
	}
	if email == "" || token == "" {
		return false, errors.New("APP2IT_BOOTSTRAP_ADMIN_EMAIL and APP2IT_BOOTSTRAP_ADMIN_TOKEN must be set together")
	}
	if err := ValidateToken(token); err != nil {
		return false, fmt.Errorf("APP2IT_BOOTSTRAP_ADMIN_TOKEN: %w", err)
	}
	email, err := NormalizeEmail(email)
	if err != nil {
		return false, fmt.Errorf("APP2IT_BOOTSTRAP_ADMIN_EMAIL: %w", err)
	}

	n, err := st.CountUsers(ctx)
	if err != nil {
		return false, fmt.Errorf("count users: %w", err)
	}
	if n > 0 {
		return false, nil
	}

	u := &models.User{ID: ids.New("usr"), Email: email, Name: "Admin", IsAdmin: true}
	if err := st.CreateUser(ctx, u); err != nil {
		if errors.Is(err, store.ErrAlreadyExists) {
			// Another control plane instance bootstrapped concurrently.
			return false, nil
		}
		return false, fmt.Errorf("create admin: %w", err)
	}
	if _, err := saveToken(ctx, st, u.ID, "bootstrap", token); err != nil {
		return false, err
	}
	return true, nil
}
