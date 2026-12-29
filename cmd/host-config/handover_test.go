package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/hostconfig"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// memSecrets is an in-memory Secrets Manager holding one value per ID.
type memSecrets struct {
	mu     sync.Mutex
	values map[string]string
}

func (m *memSecrets) GetSecretValue(_ context.Context, in *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.values[aws.ToString(in.SecretId)]
	if !ok {
		return nil, errors.New("no such secret")
	}
	return &secretsmanager.GetSecretValueOutput{SecretString: aws.String(v)}, nil
}

func (m *memSecrets) PutSecretValue(_ context.Context, in *secretsmanager.PutSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[aws.ToString(in.SecretId)] = aws.ToString(in.SecretString)
	return &secretsmanager.PutSecretValueOutput{}, nil
}

// handoverFixture is a control plane whose first admin was created from a
// host configuration, as on a freshly installed host.
type handoverFixture struct {
	secrets   *memSecrets
	newAPI    func(string) adminAPI
	bootstrap string
	opts      handoverOptions
}

func newHandoverFixture(t *testing.T) *handoverFixture {
	t.Helper()
	ctx := context.Background()
	tf, err := hostconfig.ParseEnv(strings.NewReader(strings.Join([]string{
		"AWS_REGION=us-east-1", "AWS_ARTIFACT_BUCKET=b", "AWS_EXECUTION_ROLE_ARN=arn:aws:iam::1:role/r",
		"SECRETS_KMS_KEY_ID=k", "AWS_APPS_KMS_KEY_ARN=a", "TENANT_DB_HOST=db.example", "AURORA_MASTER_SECRET_ARN=arn:m",
		"LAMBDA_NETWORK_CONNECTOR_ARN=arn:c", "GIT_BACKUP_BUCKET=repos",
	}, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := hostconfig.Build(tf, nil, hostconfig.Options{PublicURL: "https://api.example.net", AdminEmail: "ops@example.net"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cfg)
	secrets := &memSecrets{values: map[string]string{"host": string(raw)}}

	st := store.NewMemStore()
	cp := cfg[hostconfig.ControlPlane]
	if ok, err := auth.Bootstrap(ctx, st, cp["APP2IT_BOOTSTRAP_ADMIN_EMAIL"], cp["APP2IT_BOOTSTRAP_ADMIN_TOKEN"]); err != nil || !ok {
		t.Fatalf("bootstrap: %v %v", ok, err)
	}
	server := httptest.NewServer(api.NewHandler(st, nil, ""))
	t.Cleanup(server.Close)
	return &handoverFixture{
		secrets: secrets,
		newAPI: func(token string) adminAPI {
			return &client.Client{BaseURL: server.URL, Token: token, HTTP: server.Client()}
		},
		bootstrap: cp["APP2IT_BOOTSTRAP_ADMIN_TOKEN"],
		opts:      handoverOptions{SecretID: "host", TokenFile: filepath.Join(t.TempDir(), "admin-token"), TokenName: "ops-laptop"},
	}
}

func (f *handoverFixture) config(t *testing.T) hostconfig.Config {
	t.Helper()
	var c hostconfig.Config
	if err := json.Unmarshal([]byte(f.secrets.values["host"]), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHandoverRetiresBootstrapToken(t *testing.T) {
	f := newHandoverFixture(t)
	ctx := context.Background()
	if err := handover(ctx, f.secrets, f.newAPI, f.opts, io.Discard); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(f.opts.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v", info.Mode().Perm())
	}
	data, _ := os.ReadFile(f.opts.TokenFile)
	personal := strings.TrimSpace(string(data))
	if err := requireAdmin(ctx, f.newAPI(personal)); err != nil {
		t.Fatalf("new admin token: %v", err)
	}
	if _, err := f.newAPI(f.bootstrap).Me(ctx); err == nil {
		t.Error("bootstrap token still works")
	}
	tokens, err := f.newAPI(personal).ListTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].Name != "ops-laptop" {
		t.Errorf("tokens after handover = %+v", tokens)
	}
	if hostconfig.HasBootstrapAdmin(f.config(t)) {
		t.Error("bootstrap admin still in the configuration")
	}

	// A second run finds nothing to do and keeps the admin's token.
	if err := handover(ctx, f.secrets, f.newAPI, f.opts, io.Discard); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if err := requireAdmin(ctx, f.newAPI(personal)); err != nil {
		t.Errorf("rerun broke the admin token: %v", err)
	}
}

// An interrupted run (token created, bootstrap not yet revoked) completes on
// rerun with the saved token instead of creating another.
func TestHandoverResumesWithSavedToken(t *testing.T) {
	f := newHandoverFixture(t)
	ctx := context.Background()
	created, err := f.newAPI(f.bootstrap).CreateScopedToken(ctx, models.CreateTokenRequest{Name: "ops-laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.opts.TokenFile, []byte(created.Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := handover(ctx, f.secrets, f.newAPI, f.opts, io.Discard); err != nil {
		t.Fatal(err)
	}
	tokens, err := f.newAPI(created.Token).ListTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].ID != created.APIToken.ID {
		t.Errorf("tokens after resumed handover = %+v", tokens)
	}
	if hostconfig.HasBootstrapAdmin(f.config(t)) {
		t.Error("bootstrap admin still in the configuration")
	}
}

func TestHandoverRefusesUnusableTokenFile(t *testing.T) {
	f := newHandoverFixture(t)
	ctx := context.Background()
	if err := os.WriteFile(f.opts.TokenFile, []byte("app2it_not-a-real-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := handover(ctx, f.secrets, f.newAPI, f.opts, io.Discard); err == nil {
		t.Fatal("accepted a token file that does not authenticate")
	}
	if !hostconfig.HasBootstrapAdmin(f.config(t)) {
		t.Error("retired the bootstrap admin without a working admin token")
	}
	if _, err := f.newAPI(f.bootstrap).Me(ctx); err != nil {
		t.Errorf("bootstrap token revoked by a failed handover: %v", err)
	}
}

func TestHandoverBeforeFirstStart(t *testing.T) {
	f := newHandoverFixture(t)
	f.newAPI = func(string) adminAPI {
		return &client.Client{BaseURL: "http://127.0.0.1:1", HTTP: &http.Client{}}
	}
	if err := handover(context.Background(), f.secrets, f.newAPI, f.opts, io.Discard); err == nil {
		t.Fatal("handover succeeded without a reachable control plane")
	}
	if _, err := os.Stat(f.opts.TokenFile); !errors.Is(err, os.ErrNotExist) {
		t.Error("token file written although no token was created")
	}
	if !hostconfig.HasBootstrapAdmin(f.config(t)) {
		t.Error("retired the bootstrap admin without a handover")
	}
}

func TestARNRegion(t *testing.T) {
	region, err := arnRegion("arn:aws:secretsmanager:eu-west-1:123456789012:secret:app2it-prod-host-config-AbC123")
	if err != nil || region != "eu-west-1" {
		t.Errorf("region = %q, %v", region, err)
	}
	for _, bad := range []string{"", "nope", "arn:aws:s3:::bucket", "arn:aws:secretsmanager::1:secret:x"} {
		if _, err := arnRegion(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
