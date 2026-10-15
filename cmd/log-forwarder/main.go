package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/appit-platform/appit/internal/lambdaruntime"
	"github.com/appit-platform/appit/pkg/logger"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

func main() {
	ctx := context.Background()
	secretARN := os.Getenv("LOG_INGEST_SECRET_ARN")
	if secretARN == "" {
		log.Fatal("LOG_INGEST_SECRET_ARN is required")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatal(err)
	}
	secretCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	secret, err := secretsmanager.NewFromConfig(cfg).GetSecretValue(secretCtx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(secretARN)})
	if err != nil {
		log.Fatal(fmt.Errorf("load log ingestion credential: %w", err))
	}
	forwarder := &logger.Forwarder{URL: os.Getenv("LOG_INGEST_URL"), Token: aws.ToString(secret.SecretString), Account: os.Getenv("LOG_OWNER_ACCOUNT")}
	if err := lambdaruntime.Run(ctx, os.Getenv("AWS_LAMBDA_RUNTIME_API"), forwarder.Handle); err != nil {
		log.Fatal(err)
	}
}
