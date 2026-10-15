package awstest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/appit-platform/appit/internal/testutil"
	"github.com/appit-platform/appit/pkg/dbprov"
	"github.com/jackc/pgx/v5"
)

func TestMain(m *testing.M) { code := m.Run(); testutil.StopPostgres(); os.Exit(code) }
func TestDatabaseRunner(t *testing.T) {
	adminURL, skip, err := testutil.PostgresAdminURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	p := &dbprov.Provisioner{Admin: dbprov.StaticAdmin(adminURL), Host: cfg.Host, Port: int(cfg.Port), SSLMode: "disable", ConnectionLimit: 7}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	id := "prj_smoke" + hex.EncodeToString(suffix)
	ctx := context.Background()
	t.Cleanup(func() {
		_, err := VerifyDatabase(ctx, p, DatabaseRequest{Action: "destroy", ProjectID: id})
		if err != nil {
			t.Error(err)
		}
	})
	result, err := VerifyDatabase(ctx, p, DatabaseRequest{Action: "create", ProjectID: id})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		A struct {
			ConnectionURL string `json:"connection_url"`
		} `json:"a"`
		Isolated bool `json:"isolated"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if !created.Isolated || created.A.ConnectionURL == "" {
		t.Fatalf("missing tenant result: %s", body)
	}
	for range 2 {
		if got, err := ReadTenant(ctx, created.A.ConnectionURL); err != nil || got != "persisted" {
			t.Fatalf("read=%q,error=%v", got, err)
		}
	}
	if _, err := VerifyDatabase(ctx, p, DatabaseRequest{Action: "destroy", ProjectID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTenant(ctx, created.A.ConnectionURL); err == nil {
		t.Fatal("destroyed tenant still readable")
	}
}

func TestMetadataRunner(t *testing.T) {
	adminURL, skip, err := testutil.PostgresAdminURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	p := &dbprov.Provisioner{Admin: dbprov.StaticAdmin(adminURL)}
	result, err := VerifyDatabase(context.Background(), p, DatabaseRequest{Action: "metadata", ProjectID: "prj_smoke" + hex.EncodeToString(suffix)})
	if err != nil {
		t.Fatal(err)
	}
	if r := result.(map[string]any); r["metadata"] != true || r["leftovers"] != 0 {
		t.Fatalf("result = %v", result)
	}
}
