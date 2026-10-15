// host-config writes the hosted daemons' configuration to the Secrets
// Manager secret read by scripts/install-control-plane.sh. Credential values
// are generated (or preserved from the current secret) and written directly
// to Secrets Manager; they are never printed.
//
//	terraform -chdir=infra/aws output -raw control_plane_env |
//	  host-config --secret-id ARN --public-url https://api.example.com --admin-email ops@example.com
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"

	"github.com/appit-platform/appit/pkg/hostconfig"
)

type secretsAPI interface {
	GetSecretValue(ctx context.Context, in *secretsmanager.GetSecretValueInput, opts ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
	PutSecretValue(ctx context.Context, in *secretsmanager.PutSecretValueInput, opts ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error)
}

type options struct {
	SecretID        string
	LogIngestSecret string
	hostconfig.Options
}

func main() {
	var o options
	envFile := flag.String("terraform-env", "-", "file holding terraform output -raw control_plane_env (- for stdin)")
	endpoint := flag.String("endpoint", "", "Secrets Manager endpoint override (emulators only)")
	flag.StringVar(&o.SecretID, "secret-id", "", "ARN of the host configuration secret (control_plane_config_secret_arn)")
	flag.StringVar(&o.PublicURL, "public-url", "", "public HTTPS origin (control_plane_public_url)")
	flag.StringVar(&o.AdminEmail, "admin-email", "", "bootstrap admin email")
	flag.StringVar(&o.LogIngestSecret, "log-ingest-secret", "", "optional ARN of the log forwarder's ingest secret (log_ingest_secret_arn); a token is generated into it if empty")
	flag.BoolVar(&o.Rotate, "rotate", false, "generate new internal token, metadata password and bootstrap admin token (restart the daemons afterwards)")
	flag.Parse()

	in := io.Reader(os.Stdin)
	if *envFile != "-" {
		f, err := os.Open(*envFile)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		in = f
	}
	tf, err := hostconfig.ParseEnv(in)
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(tf["AWS_REGION"]))
	if err != nil {
		log.Fatalf("load AWS config: %v", err)
	}
	client := secretsmanager.NewFromConfig(cfg, func(opt *secretsmanager.Options) {
		if *endpoint != "" {
			opt.BaseEndpoint = aws.String(*endpoint)
		}
	})
	keys, err := run(ctx, client, tf, o)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Wrote host configuration to %s\n", o.SecretID)
	for _, daemon := range []string{hostconfig.ControlPlane, hostconfig.GitServer} {
		fmt.Printf("  %s: %v\n", daemon, keys[daemon])
	}
	fmt.Println("Read the bootstrap admin token from the secret (control-plane APPIT_BOOTSTRAP_ADMIN_TOKEN) when logging in.")
}

// run builds the configuration and stores it, returning the variable names
// written per daemon.
func run(ctx context.Context, client secretsAPI, tf map[string]string, o options) (map[string][]string, error) {
	if o.SecretID == "" {
		return nil, errors.New("--secret-id is required")
	}
	existing, err := readExisting(ctx, client, o.SecretID)
	if err != nil {
		return nil, err
	}
	newIngestToken := false
	if o.LogIngestSecret != "" {
		token, err := readOptional(ctx, client, o.LogIngestSecret)
		if err != nil {
			return nil, fmt.Errorf("read log ingest secret: %w", err)
		}
		if token == "" || o.Rotate {
			token, newIngestToken = hostconfig.NewToken(), true
		}
		o.LogIngestToken = token
	}
	c, err := hostconfig.Build(tf, existing, o.Options)
	if err != nil {
		return nil, err
	}
	// The forwarder's copy is written first: if the configuration write then
	// fails, rerunning reads it back instead of generating another.
	if newIngestToken {
		if _, err := client.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: aws.String(o.LogIngestSecret), SecretString: aws.String(o.LogIngestToken)}); err != nil {
			return nil, fmt.Errorf("write log ingest secret: %w", err)
		}
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	if _, err := client.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: aws.String(o.SecretID), SecretString: aws.String(string(raw))}); err != nil {
		return nil, fmt.Errorf("write configuration secret: %w", err)
	}
	keys := map[string][]string{}
	for daemon, env := range c {
		for k := range env {
			keys[daemon] = append(keys[daemon], k)
		}
		sort.Strings(keys[daemon])
	}
	return keys, nil
}

// readOptional returns a secret's value, or "" if it has none yet (a secret
// created by Terraform has no version until the first write).
func readOptional(ctx context.Context, client secretsAPI, id string) (string, error) {
	out, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(id)})
	var notFound *types.ResourceNotFoundException
	if errors.As(err, &notFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return aws.ToString(out.SecretString), nil
}

// readExisting returns the current configuration, or nil if the secret has
// no value yet.
func readExisting(ctx context.Context, client secretsAPI, id string) (hostconfig.Config, error) {
	raw, err := readOptional(ctx, client, id)
	if err != nil {
		return nil, fmt.Errorf("read configuration secret: %w", err)
	}
	if raw == "" {
		return nil, nil
	}
	var c hostconfig.Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil, fmt.Errorf("current configuration secret is not a daemon map: %w", err)
	}
	return c, nil
}
