package logger

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
)

type SubscriptionAPI interface {
	CreateLogGroup(context.Context, *cloudwatchlogs.CreateLogGroupInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogGroupOutput, error)
	PutSubscriptionFilter(context.Context, *cloudwatchlogs.PutSubscriptionFilterInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutSubscriptionFilterOutput, error)
}
type Subscriptions struct {
	API          SubscriptionAPI
	ForwarderARN string
}

func NewSubscriptions(ctx context.Context, region, forwarderARN string) (*Subscriptions, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, err
	}
	return &Subscriptions{API: cloudwatchlogs.NewFromConfig(cfg), ForwarderARN: forwarderARN}, nil
}

var managedFunction = regexp.MustCompile(`^app2?it-[a-zA-Z0-9_-]+$`)

// Configure creates the managed group before first invocation and idempotently
// installs one appit-owned filter. It never subscribes the forwarder's own logs.
func (s *Subscriptions) Configure(ctx context.Context, functionName string) error {
	if !managedFunction.MatchString(functionName) || s.ForwarderARN == "" {
		return fmt.Errorf("invalid managed log subscription")
	}
	group := "/aws/lambda/web/" + functionName
	_, err := s.API.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group)})
	var exists *types.ResourceAlreadyExistsException
	if err != nil && !errors.As(err, &exists) {
		return fmt.Errorf("create runtime log group: %w", err)
	}
	_, err = s.API.PutSubscriptionFilter(ctx, &cloudwatchlogs.PutSubscriptionFilterInput{LogGroupName: aws.String(group), FilterName: aws.String("appit-runtime"), FilterPattern: aws.String(""), DestinationArn: aws.String(s.ForwarderARN)})
	if err != nil {
		return fmt.Errorf("configure runtime log subscription: %w", err)
	}
	return nil
}
