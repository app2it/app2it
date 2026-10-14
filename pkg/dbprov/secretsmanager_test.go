package dbprov

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/appit-platform/appit/internal/testutil"
)

func TestSecretsManagerAdminOnFloci(t *testing.T) {
	endpoint, skip, err := testutil.FlociURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")

	src, err := NewSecretsManagerAdmin(ctx, "us-east-1", endpoint, SecretsManagerAdmin{Host: "cluster.example", Port: 5432, SSLMode: "require"})
	if err != nil {
		t.Fatal(err)
	}
	client := src.Client.(*secretsmanager.Client)
	create := func(name, value string) string {
		t.Helper()
		out, err := client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String(name + testProjectID()), SecretString: aws.String(value)})
		if err != nil {
			t.Fatalf("create secret on Floci: %v", err)
		}
		return aws.ToString(out.ARN)
	}

	// RDS-managed master secrets hold only username and password.
	src.SecretID = create("rds-managed-", `{"username":"postgres","password":"p@ss:word/1"}`)
	got, err := src.AdminURL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := "postgres://postgres:p%40ss%3Aword%2F1@cluster.example:5432/postgres?sslmode=require"; got != want {
		t.Errorf("AdminURL = %s, want %s", got, want)
	}

	// Secrets that include host and port take precedence over configuration.
	src.SecretID = create("full-", `{"username":"admin","password":"pw","host":"writer.example","port":5433}`)
	if got, err := src.AdminURL(ctx); err != nil || got != "postgres://admin:pw@writer.example:5433/postgres?sslmode=require" {
		t.Errorf("AdminURL = %s, %v", got, err)
	}

	src.SecretID = create("bad-", `{"username":"x"}`)
	if _, err := src.AdminURL(ctx); err == nil {
		t.Error("a secret without a password must fail")
	}
}
