// host-config writes the hosted daemons' configuration to the Secrets
// Manager secret read by scripts/install-control-plane.sh. Credential values
// are generated (or preserved from the current secret) and written directly
// to Secrets Manager; they are never printed.
//
//	scripts/tf.sh <env> output -raw control_plane_env |
//	  host-config --secret-id ARN --public-url https://api.example.com --admin-email ops@example.com
//
// Once the control plane has created the first admin, hand over from the
// bootstrap token to one of the admin's own and retire the bootstrap token:
//
//	host-config --secret-id ARN --public-url https://api.example.com \
//	  --retire-bootstrap-admin --admin-token-file ~/app2it-admin-token
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"

	apiclient "github.com/app2it/app2it/pkg/client"
	"github.com/app2it/app2it/pkg/hostconfig"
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
	flag.StringVar(&o.AdminEmail, "admin-email", "", "bootstrap admin email (not needed once the bootstrap admin is retired)")
	flag.StringVar(&o.LogIngestSecret, "log-ingest-secret", "", "optional ARN of the log forwarder's ingest secret (log_ingest_secret_arn); a token is generated into it if empty")
	flag.BoolVar(&o.Rotate, "rotate", false, "generate new internal token, metadata password and bootstrap admin token (restart the daemons afterwards)")
	flag.StringVar(&o.OIDCIssuerURL, "oidc-issuer", "", "single sign-on: the identity provider's issuer URL (kept when omitted)")
	flag.StringVar(&o.OIDCClientID, "oidc-client-id", "", "single sign-on: app2it's client ID at the identity provider")
	secretFile := flag.String("oidc-client-secret-file", "", "single sign-on: file holding the client secret (never pass it as an argument)")
	flag.BoolVar(&o.DisableSSO, "disable-sso", false, "remove the single sign-on settings")
	flag.StringVar(&o.SSOBrowserIdleTimeout, "sso-browser-idle-timeout", "", "browser inactivity timeout (default 1h; kept when omitted)")
	flag.StringVar(&o.SSOBrowserMaxLifetime, "sso-browser-max-lifetime", "", "browser absolute session lifetime (default 24h; kept when omitted)")
	flag.StringVar(&o.GitHubAppID, "github-app-id", "", "GitHub App: its numeric App ID (kept when omitted)")
	githubKeyFile := flag.String("github-app-key-file", "", "GitHub App: file holding its PEM private key")
	githubSecretFile := flag.String("github-webhook-secret-file", "", "GitHub App: file holding its webhook secret (never pass it as an argument)")
	flag.StringVar(&o.GitHubAPIURL, "github-api-url", "", "GitHub Enterprise Server only: https://<host>/api/v3")
	flag.StringVar(&o.GitHubWebURL, "github-web-url", "", "GitHub Enterprise Server only: https://<host>")
	flag.BoolVar(&o.DisableGitHub, "disable-github", false, "remove the GitHub App settings")
	flag.StringVar(&o.CheckSecrets, "check-secrets", "", "deploy check mode for secrets: off, report or block (kept when omitted)")
	flag.StringVar(&o.CheckDependencies, "check-dependencies", "", "deploy check mode for vulnerable and malicious packages: off, report or block (kept when omitted)")
	flag.StringVar(&o.CheckSignIn, "check-signin", "", "deploy check mode for app sign-in: off, report or block; block needs single sign-on (kept when omitted)")
	flag.StringVar(&o.CheckOwner, "check-owner", "", "deploy check mode for project owners: off, report or block (kept when omitted)")
	flag.StringVar(&o.PreviewRuntimes, "preview-runtimes", "", "apps on Lambda runtimes AWS still calls a preview, such as Python: allow or refuse (kept when omitted)")
	flag.StringVar(&o.TokenMaxLifetime, "token-max-lifetime", "", "longest a new API token may last, such as 720h, or none for no maximum (kept when omitted)")
	retire := flag.Bool("retire-bootstrap-admin", false, "create the first admin's own token, revoke the bootstrap token and remove it from the secret")
	tokenFile := flag.String("admin-token-file", "", "with --retire-bootstrap-admin: file for the admin's new token (created 0600; reused if it already holds a working token)")
	tokenName := flag.String("token-name", "first-admin", "with --retire-bootstrap-admin: name of the admin's new token")
	flag.Parse()

	if *retire {
		region, err := arnRegion(o.SecretID)
		if err != nil {
			log.Fatal(err)
		}
		public, err := url.Parse(o.PublicURL)
		if err != nil || public.Scheme != "https" || public.Host == "" {
			log.Fatal("--public-url must be the control plane's https origin")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		client := newSecretsClient(ctx, region, *endpoint)
		newAPI := func(token string) adminAPI {
			return &apiclient.Client{BaseURL: public.Scheme + "://" + public.Host, Token: token}
		}
		if err := handover(ctx, client, newAPI, handoverOptions{SecretID: o.SecretID, TokenFile: *tokenFile, TokenName: *tokenName}, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}

	if *secretFile != "" {
		data, err := os.ReadFile(*secretFile)
		if err != nil {
			log.Fatalf("read OIDC client secret: %v", err)
		}
		o.OIDCClientSecret = strings.TrimSpace(string(data))
	}

	if *githubKeyFile != "" {
		data, err := os.ReadFile(*githubKeyFile)
		if err != nil {
			log.Fatalf("read GitHub App key: %v", err)
		}
		o.GitHubAppPrivateKey = data
	}
	if *githubSecretFile != "" {
		data, err := os.ReadFile(*githubSecretFile)
		if err != nil {
			log.Fatalf("read GitHub webhook secret: %v", err)
		}
		o.GitHubWebhookSecret = strings.TrimSpace(string(data))
	}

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
	client := newSecretsClient(ctx, tf["AWS_REGION"], *endpoint)
	keys, err := run(ctx, client, tf, o)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Wrote host configuration to %s\n", o.SecretID)
	for _, daemon := range []string{hostconfig.ControlPlane, hostconfig.GitServer} {
		fmt.Printf("  %s: %v\n", daemon, keys[daemon])
	}
	if slices.Contains(keys[hostconfig.ControlPlane], "APP2IT_BOOTSTRAP_ADMIN_TOKEN") {
		fmt.Println("After the first start, run host-config --retire-bootstrap-admin to give the first admin their own token.")
	}
}

func newSecretsClient(ctx context.Context, region, endpoint string) *secretsmanager.Client {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		log.Fatalf("load AWS config: %v", err)
	}
	return secretsmanager.NewFromConfig(cfg, func(opt *secretsmanager.Options) {
		if endpoint != "" {
			opt.BaseEndpoint = aws.String(endpoint)
		}
	})
}

// arnRegion returns the region of a Secrets Manager ARN.
func arnRegion(arn string) (string, error) {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" || parts[2] != "secretsmanager" || parts[3] == "" {
		return "", fmt.Errorf("--secret-id must be a Secrets Manager ARN, got %q", arn)
	}
	return parts[3], nil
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
