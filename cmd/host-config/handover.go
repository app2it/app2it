package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/hostconfig"
	"github.com/app2it/app2it/pkg/models"
)

// adminAPI is the part of the control plane API the handover uses
// (*client.Client).
type adminAPI interface {
	Me(ctx context.Context) (*models.User, error)
	CreateScopedToken(ctx context.Context, req models.CreateTokenRequest) (*models.CreateTokenResponse, error)
	ListTokens(ctx context.Context) ([]models.APIToken, error)
	RevokeToken(ctx context.Context, id string) error
}

type handoverOptions struct {
	SecretID  string
	TokenFile string
	TokenName string
}

// handover moves the first admin off the bootstrap token: it creates a token
// of their own (written to TokenFile, 0600), revokes the bootstrap token, and
// removes the bootstrap admin from the configuration secret. Each step is
// safe to repeat, so an interrupted run can be rerun: an existing TokenFile
// is reused if it still authenticates the admin.
func handover(ctx context.Context, secrets secretsAPI, newAPI func(token string) adminAPI, o handoverOptions, out io.Writer) error {
	if o.SecretID == "" || o.TokenFile == "" {
		return errors.New("--secret-id and --admin-token-file are required")
	}
	if o.TokenName == "" {
		o.TokenName = "first-admin"
	}
	existing, err := readExisting(ctx, secrets, o.SecretID)
	if err != nil {
		return err
	}
	if existing == nil {
		return errors.New("the configuration secret is empty; run host-config first")
	}
	if !hostconfig.HasBootstrapAdmin(existing) {
		fmt.Fprintln(out, "The bootstrap admin token is already retired.")
		return nil
	}
	bootstrap := existing[hostconfig.ControlPlane]["APP2IT_BOOTSTRAP_ADMIN_TOKEN"]

	personal, err := adminToken(ctx, newAPI, bootstrap, o, out)
	if err != nil {
		return err
	}
	admin := newAPI(personal)
	tokens, err := admin.ListTokens(ctx)
	if err != nil {
		return fmt.Errorf("list the admin's tokens: %w", err)
	}
	prefix := auth.DisplayPrefix(bootstrap)
	for _, t := range tokens {
		if t.Prefix == prefix {
			if err := admin.RevokeToken(ctx, t.ID); err != nil {
				return fmt.Errorf("revoke the bootstrap token: %w", err)
			}
			fmt.Fprintf(out, "Revoked the bootstrap token (%s).\n", t.ID)
		}
	}
	if _, err := newAPI(bootstrap).Me(ctx); err == nil {
		return errors.New("the bootstrap token still authenticates after revocation; not retiring it")
	}

	raw, err := json.Marshal(hostconfig.Retire(existing))
	if err != nil {
		return err
	}
	if _, err := secrets.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: aws.String(o.SecretID), SecretString: aws.String(string(raw))}); err != nil {
		return fmt.Errorf("write configuration secret: %w", err)
	}
	fmt.Fprintln(out, "Removed the bootstrap admin from the host configuration.")
	return nil
}

// adminToken returns the first admin's own token: the one in TokenFile if it
// already authenticates an admin, otherwise a new one created with the
// bootstrap token and written to TokenFile.
func adminToken(ctx context.Context, newAPI func(string) adminAPI, bootstrap string, o handoverOptions, out io.Writer) (string, error) {
	data, err := os.ReadFile(o.TokenFile)
	switch {
	case err == nil:
		token := strings.TrimSpace(string(data))
		if err := requireAdmin(ctx, newAPI(token)); err != nil {
			return "", fmt.Errorf("%s does not hold a working admin token (%w); move it aside and rerun", o.TokenFile, err)
		}
		fmt.Fprintf(out, "Using the admin token already in %s.\n", o.TokenFile)
		return token, nil
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}

	api := newAPI(bootstrap)
	if err := requireAdmin(ctx, api); err != nil {
		return "", fmt.Errorf("bootstrap token: %w (has the control plane started and created the first admin?)", err)
	}
	// It never expires, so it still works if single sign-on breaks. An
	// installation with a maximum lifetime refuses that and gets its default.
	created, err := api.CreateScopedToken(ctx, models.CreateTokenRequest{Name: o.TokenName, ExpiresIn: "never"})
	var refused *client.HTTPError
	if errors.As(err, &refused) && refused.Status == http.StatusBadRequest {
		created, err = api.CreateScopedToken(ctx, models.CreateTokenRequest{Name: o.TokenName})
	}
	if err != nil {
		return "", fmt.Errorf("create the admin's token: %w", err)
	}
	f, err := os.OpenFile(o.TokenFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("save the admin's token: %w", err)
	}
	if _, err := fmt.Fprintln(f, created.Token); err != nil {
		f.Close()
		return "", fmt.Errorf("save the admin's token: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("save the admin's token: %w", err)
	}
	fmt.Fprintf(out, "Created admin token %q in %s (mode 0600).\n", o.TokenName, o.TokenFile)
	return created.Token, nil
}

func requireAdmin(ctx context.Context, api adminAPI) error {
	u, err := api.Me(ctx)
	if err != nil {
		return err
	}
	if !u.IsAdmin {
		return fmt.Errorf("%s is not a platform admin", u.Email)
	}
	return nil
}
