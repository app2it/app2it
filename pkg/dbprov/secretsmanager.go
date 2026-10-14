package dbprov

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// SecretsManagerAPI is the part of the Secrets Manager client used here.
type SecretsManagerAPI interface {
	GetSecretValue(ctx context.Context, in *secretsmanager.GetSecretValueInput, opts ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

// SecretsManagerAdmin reads the cluster master credentials from a Secrets
// Manager secret (AURORA_MASTER_SECRET_ARN). RDS-managed master secrets hold
// only username and password, so the host comes from configuration unless
// the secret includes it.
type SecretsManagerAdmin struct {
	Client   SecretsManagerAPI
	SecretID string
	Host     string // used when the secret has no host
	Port     int    // used when the secret has no port
	Database string // maintenance database, default "postgres"
	SSLMode  string
}

// NewSecretsManagerAdmin uses AWS configuration from the environment;
// endpoint, when set, targets an emulator such as Floci.
func NewSecretsManagerAdmin(ctx context.Context, region, endpoint string, admin SecretsManagerAdmin) (*SecretsManagerAdmin, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	admin.Client = secretsmanager.NewFromConfig(cfg, func(o *secretsmanager.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	})
	return &admin, nil
}

type masterSecret struct {
	Username string          `json:"username"`
	Password string          `json:"password"`
	Host     string          `json:"host"`
	Port     json.RawMessage `json:"port"` // RDS writes a number; tolerate a string
	DBName   string          `json:"dbname"`
}

// AdminURL fetches the secret and builds a connection URL. It is read on
// every call so rotated passwords are picked up.
func (s *SecretsManagerAdmin) AdminURL(ctx context.Context) (string, error) {
	out, err := s.Client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(s.SecretID)})
	if err != nil {
		return "", fmt.Errorf("read master secret: %w", err)
	}
	var sec masterSecret
	if err := json.Unmarshal([]byte(aws.ToString(out.SecretString)), &sec); err != nil {
		return "", fmt.Errorf("parse master secret: %w", err)
	}
	if sec.Username == "" || sec.Password == "" {
		return "", errors.New("master secret must contain username and password")
	}
	host, port := s.Host, s.Port
	if sec.Host != "" {
		host = sec.Host
	}
	if p, err := strconv.Atoi(string(trimQuotes(sec.Port))); err == nil && p > 0 {
		port = p
	}
	if host == "" || port == 0 {
		return "", errors.New("master secret has no host/port and none is configured")
	}
	db := s.Database
	if db == "" {
		db = "postgres"
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword(sec.Username, sec.Password), Host: host + ":" + strconv.Itoa(port), Path: "/" + db}
	if s.SSLMode != "" {
		u.RawQuery = "sslmode=" + url.QueryEscape(s.SSLMode)
	}
	return u.String(), nil
}

func trimQuotes(b []byte) []byte {
	if len(b) >= 2 && b[0] == '"' && b[len(b)-1] == '"' {
		return b[1 : len(b)-1]
	}
	return b
}
