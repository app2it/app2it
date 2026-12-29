package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"

	"github.com/app2it/app2it/internal/testutil"
	"github.com/app2it/app2it/pkg/hostconfig"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.StopFloci()
	os.Exit(code)
}

// TestRunOnFloci writes a Terraform-created (valueless) secret, then
// regenerates it and checks credentials survive.
func TestRunOnFloci(t *testing.T) {
	endpoint, skip, err := testutil.FlociURL()
	if skip {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	ctx := context.Background()
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("us-east-1"))
	if err != nil {
		t.Fatal(err)
	}
	client := secretsmanager.NewFromConfig(cfg, func(o *secretsmanager.Options) { o.BaseEndpoint = aws.String(endpoint) })
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	suffix := hex.EncodeToString(b)
	host, err := client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String("host-config-" + suffix)})
	if err != nil {
		t.Fatal(err)
	}
	ingest, err := client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String("log-ingest-" + suffix), SecretString: aws.String(strings.Repeat("i", 40))})
	if err != nil {
		t.Fatal(err)
	}

	tf, err := hostconfig.ParseEnv(strings.NewReader(strings.Join([]string{
		"AWS_REGION=us-east-1", "AWS_ARTIFACT_BUCKET=b", "AWS_EXECUTION_ROLE_ARN=arn:aws:iam::1:role/r",
		"SECRETS_KMS_KEY_ID=k", "AWS_APPS_KMS_KEY_ARN=a", "TENANT_DB_HOST=db.example", "AURORA_MASTER_SECRET_ARN=arn:aws:secretsmanager:us-east-1:1:secret:m",
		"LAMBDA_NETWORK_CONNECTOR_ARN=arn:c", "LOG_OWNER_ACCOUNT=000000000000", "GIT_BACKUP_BUCKET=repos",
	}, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	o := options{SecretID: aws.ToString(host.ARN), LogIngestSecret: aws.ToString(ingest.ARN),
		Options: hostconfig.Options{PublicURL: "https://api.example.net", AdminEmail: "ops@example.net"}}
	read := func() hostconfig.Config {
		t.Helper()
		out, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: host.ARN})
		if err != nil {
			t.Fatal(err)
		}
		var c hostconfig.Config
		if err := json.Unmarshal([]byte(aws.ToString(out.SecretString)), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	keys, err := run(ctx, client, tf, o)
	if err != nil {
		t.Fatalf("first write: %v", err)
	}
	if len(keys[hostconfig.GitServer]) == 0 || len(keys[hostconfig.ControlPlane]) == 0 {
		t.Fatalf("keys = %v", keys)
	}
	first := read()
	if first[hostconfig.ControlPlane]["LOG_INGEST_TOKEN"] != strings.Repeat("i", 40) {
		t.Error("log ingest token not copied from the forwarder secret")
	}
	if _, err := run(ctx, client, tf, o); err != nil {
		t.Fatalf("regenerate: %v", err)
	}
	second := read()
	if second[hostconfig.ControlPlane]["LOG_INGEST_TOKEN"] != strings.Repeat("i", 40) {
		t.Error("existing ingest token not kept")
	}

	// A Terraform-created ingest secret without a value gets a generated
	// token, shared with the control plane.
	empty, err := client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String("log-ingest-empty-" + suffix)})
	if err != nil {
		t.Fatal(err)
	}
	o.LogIngestSecret = aws.ToString(empty.ARN)
	if _, err := run(ctx, client, tf, o); err != nil {
		t.Fatalf("generate ingest token: %v", err)
	}
	out, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: empty.ARN})
	if err != nil {
		t.Fatal(err)
	}
	generated := aws.ToString(out.SecretString)
	if len(generated) < 32 || read()[hostconfig.ControlPlane]["LOG_INGEST_TOKEN"] != generated {
		t.Error("generated ingest token not shared with the control plane")
	}
	for _, k := range []string{"DATABASE_URL", "APP2IT_INTERNAL_TOKEN", "APP2IT_BOOTSTRAP_ADMIN_TOKEN"} {
		if first[hostconfig.ControlPlane][k] != second[hostconfig.ControlPlane][k] {
			t.Errorf("%s changed on regeneration", k)
		}
	}
}
