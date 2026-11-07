package auth

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

var ctx = context.Background()

func TestNewToken(t *testing.T) {
	tok := NewToken()
	if !regexp.MustCompile(`^app2it_[A-Z2-7]{52}$`).MatchString(tok) {
		t.Fatalf("unexpected token format %q", tok)
	}
	if NewToken() == tok {
		t.Fatal("tokens must be random")
	}
	if err := ValidateToken(tok); err != nil {
		t.Fatalf("generated token fails validation: %v", err)
	}
	if DisplayPrefix(tok) != tok[:12] {
		t.Fatalf("DisplayPrefix = %q", DisplayPrefix(tok))
	}
}

func TestValidateToken(t *testing.T) {
	for _, bad := range []string{"", "appit_short", "github_" + strings.Repeat("a", 40)} {
		if ValidateToken(bad) == nil {
			t.Errorf("ValidateToken(%q) = nil, want error", bad)
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	if got, err := NormalizeEmail("  Ada@Example.COM "); err != nil || got != "ada@example.com" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, bad := range []string{"", "ada", "Ada <ada@example.com>", "a@b@c"} {
		if _, err := NormalizeEmail(bad); !errors.Is(err, ErrInvalidEmail) {
			t.Errorf("NormalizeEmail(%q) err = %v, want ErrInvalidEmail", bad, err)
		}
	}
}

func TestCreateUserAndAuthenticate(t *testing.T) {
	st := store.NewMemStore()
	u, token, err := CreateUser(ctx, st, "Ada@example.com", " Ada ", true)
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "ada@example.com" || u.Name != "Ada" || !u.IsAdmin {
		t.Fatalf("unexpected user %+v", u)
	}
	if _, _, err := CreateUser(ctx, st, "ada@EXAMPLE.com", "", false); !errors.Is(err, store.ErrAlreadyExists) {
		t.Fatalf("duplicate email err = %v", err)
	}

	got, tok, err := Authenticate(ctx, st, token)
	if err != nil || got.ID != u.ID {
		t.Fatalf("authenticate: %+v, %v", got, err)
	}
	if tok.TokenHash != HashToken(token) || tok.Name != "initial" {
		t.Fatalf("unexpected token record %+v", tok)
	}
	// The first use is recorded.
	stored, _ := st.GetAPITokenByHash(ctx, HashToken(token))
	if stored.LastUsedAt == nil {
		t.Fatal("LastUsedAt not recorded on first use")
	}

	for _, bad := range []string{"", "nope", NewToken(), strings.TrimPrefix(token, TokenPrefix)} {
		if _, _, err := Authenticate(ctx, st, bad); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("Authenticate(%q) err = %v, want ErrInvalidToken", bad, err)
		}
	}
}

func TestAuthenticateThrottlesLastUsed(t *testing.T) {
	st := store.NewMemStore()
	_, token, err := CreateUser(ctx, st, "ada@example.com", "", false)
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := st.GetAPITokenByHash(ctx, HashToken(token))
	recent := time.Now().Add(-10 * time.Second).UTC().Truncate(time.Microsecond)
	if err := st.TouchAPIToken(ctx, tok.ID, recent); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Authenticate(ctx, st, token); err != nil {
		t.Fatal(err)
	}
	tok, _ = st.GetAPITokenByHash(ctx, HashToken(token))
	if !tok.LastUsedAt.Equal(recent) {
		t.Fatalf("LastUsedAt rewritten within the throttle window: %v -> %v", recent, tok.LastUsedAt)
	}
}

func TestBootstrap(t *testing.T) {
	token := NewToken()

	t.Run("creates admin when no users exist", func(t *testing.T) {
		st := store.NewMemStore()
		created, err := Bootstrap(ctx, st, " Root@Example.com", token)
		if err != nil || !created {
			t.Fatalf("created=%v err=%v", created, err)
		}
		u, _, err := Authenticate(ctx, st, token)
		if err != nil || !u.IsAdmin || u.Email != "root@example.com" {
			t.Fatalf("bootstrap admin: %+v, %v", u, err)
		}
		// Running again is a no-op.
		if created, err := Bootstrap(ctx, st, "root@example.com", token); err != nil || created {
			t.Fatalf("second run: created=%v err=%v", created, err)
		}
	})

	t.Run("ignored once users exist", func(t *testing.T) {
		st := store.NewMemStore()
		if err := st.CreateUser(ctx, &models.User{ID: "usr_1", Email: "a@example.com"}); err != nil {
			t.Fatal(err)
		}
		if created, err := Bootstrap(ctx, st, "root@example.com", token); err != nil || created {
			t.Fatalf("created=%v err=%v", created, err)
		}
		if _, _, err := Authenticate(ctx, st, token); !errors.Is(err, ErrInvalidToken) {
			t.Fatal("bootstrap token must not be installed when users exist")
		}
	})

	t.Run("unset is a no-op", func(t *testing.T) {
		if created, err := Bootstrap(ctx, store.NewMemStore(), "", ""); err != nil || created {
			t.Fatalf("created=%v err=%v", created, err)
		}
	})

	for name, args := range map[string][2]string{
		"email without token": {"root@example.com", ""},
		"token without email": {"", token},
		"weak token":          {"root@example.com", "appit_password"},
		"bad email":           {"root", token},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Bootstrap(ctx, store.NewMemStore(), args[0], args[1]); err == nil {
				t.Fatal("expected configuration error")
			}
		})
	}
}

func TestAuthenticateRejectsExpiredTokens(t *testing.T) {
	st := store.NewMemStore()
	u, _, err := CreateUser(ctx, st, "ada@example.com", "Ada", false)
	if err != nil {
		t.Fatal(err)
	}
	live, _, err := IssueExpiringToken(ctx, st, u.ID, "sso:laptop", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, tok, err := Authenticate(ctx, st, live); err != nil || tok.ExpiresAt == nil {
		t.Fatalf("live expiring token: %+v, %v", tok, err)
	}
	plaintext, rec := NewTokenRecord(u.ID, "old")
	past := time.Now().Add(-time.Minute)
	rec.ExpiresAt = &past
	if err := st.CreateAPIToken(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Authenticate(ctx, st, plaintext); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired token: err = %v, want ErrInvalidToken", err)
	}
}

// A disabled user's tokens stop working at once and work again on enable.
func TestAuthenticateRejectsDisabledUser(t *testing.T) {
	st := store.NewMemStore()
	u, token, err := CreateUser(ctx, st, "ada@example.com", "Ada", false)
	if err != nil {
		t.Fatal(err)
	}
	ev := func(action string) *models.AuditEvent {
		return &models.AuditEvent{ID: "aud_" + action, ActorID: "usr_admin", Action: action, TargetType: "user", TargetID: u.ID}
	}
	if err := st.SetUserDisabled(ctx, u.ID, true, ev(models.AuditUserDisable)); err != nil {
		t.Fatal(err)
	}
	_, _, err = Authenticate(ctx, st, token)
	if !errors.Is(err, ErrUserDisabled) || !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("disabled user: err = %v, want ErrUserDisabled (an ErrInvalidToken)", err)
	}
	if err := st.SetUserDisabled(ctx, u.ID, false, ev(models.AuditUserEnable)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Authenticate(ctx, st, token); err != nil {
		t.Fatalf("enabled user: %v", err)
	}
}

func TestTokenPrefixes(t *testing.T) {
	if got := NewToken(); !strings.HasPrefix(got, "app2it_") {
		t.Errorf("new token = %q", got[:8])
	}
	earlier := "appit_" + strings.Repeat("A", 52)
	if err := ValidateToken(earlier); err != nil {
		t.Errorf("a token from before the rename: %v", err)
	}
	if err := ValidateToken("other_" + strings.Repeat("A", 52)); err == nil {
		t.Error("accepted an unknown prefix")
	}
}

// A token issued before the rename still signs its owner in.
func TestEarlierTokenAuthenticates(t *testing.T) {
	st := store.NewMemStore()
	user, _, err := CreateUser(ctx, st, "old@example.com", "Old", false)
	if err != nil {
		t.Fatal(err)
	}
	earlier := "appit_" + strings.Repeat("B", 52)
	if err := st.CreateAPIToken(ctx, &models.APIToken{ID: "tok_old", UserID: user.ID, Name: "old", TokenHash: HashToken(earlier)}); err != nil {
		t.Fatal(err)
	}
	got, _, err := Authenticate(ctx, st, earlier)
	if err != nil || got.ID != user.ID {
		t.Fatalf("Authenticate = %+v, %v", got, err)
	}
}
