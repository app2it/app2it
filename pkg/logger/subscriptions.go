package logger

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
)

type SubscriptionAPI interface {
	CreateLogGroup(context.Context, *cloudwatchlogs.CreateLogGroupInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogGroupOutput, error)
	PutSubscriptionFilter(context.Context, *cloudwatchlogs.PutSubscriptionFilterInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutSubscriptionFilterOutput, error)
	PutRetentionPolicy(context.Context, *cloudwatchlogs.PutRetentionPolicyInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutRetentionPolicyOutput, error)
}
type Subscriptions struct {
	API SubscriptionAPI
	// ForwarderARN, when set, subscribes each app's log group to the forwarder.
	ForwarderARN string
	// RetentionDays, when above zero, is how long CloudWatch keeps each app's
	// logs. Zero keeps them indefinitely.
	RetentionDays int32
}

func NewSubscriptions(ctx context.Context, region, forwarderARN string, retentionDays int32) (*Subscriptions, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, err
	}
	return &Subscriptions{API: cloudwatchlogs.NewFromConfig(cfg), ForwarderARN: forwarderARN, RetentionDays: retentionDays}, nil
}

var managedFunction = regexp.MustCompile(`^app2it-[a-zA-Z0-9_-]+$`)

// Configure prepares an app's log group before each deploy: it creates the
// group if needed, sets its retention, and installs one app2it-owned filter
// when a forwarder is configured. It never touches the forwarder's own logs.
//
// Without a forwarder, creating the group and setting retention are best
// effort: Lambda creates the group itself, and an installation upgraded before
// its Terraform grants these actions keeps deploying, with a logged warning.
func (s *Subscriptions) Configure(ctx context.Context, functionName string) error {
	if !managedFunction.MatchString(functionName) || (s.ForwarderARN == "" && s.RetentionDays <= 0) {
		return fmt.Errorf("invalid managed log subscription")
	}
	group := "/aws/lambda/web/" + functionName
	_, err := s.API.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group)})
	var exists *types.ResourceAlreadyExistsException
	if err != nil && !errors.As(err, &exists) {
		if s.ForwarderARN != "" {
			return fmt.Errorf("create runtime log group: %w", err)
		}
		log.Printf("[app2it-control-plane] WARNING: couldn't create log group %s, so its retention isn't set: %v", group, err)
		return nil
	}
	if s.RetentionDays > 0 {
		s.setRetention(ctx, group)
		// Lambda also keeps the logs in a regional ".local" group, which it
		// creates on the first run; create it now so its retention is set too.
		local := group + ".local"
		if _, err := s.API.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(local)}); err != nil && !errors.As(err, &exists) {
			log.Printf("[app2it-control-plane] WARNING: couldn't create log group %s, so its retention isn't set: %v", local, err)
		} else {
			s.setRetention(ctx, local)
		}
	}
	if s.ForwarderARN == "" {
		return nil
	}
	_, err = s.API.PutSubscriptionFilter(ctx, &cloudwatchlogs.PutSubscriptionFilterInput{LogGroupName: aws.String(group), FilterName: aws.String("app2it-runtime"), FilterPattern: aws.String(""), DestinationArn: aws.String(s.ForwarderARN)})
	if err != nil {
		return fmt.Errorf("configure runtime log subscription: %w", err)
	}
	return nil
}

// setRetention is best effort: a missing permission logs a warning.
func (s *Subscriptions) setRetention(ctx context.Context, group string) {
	if _, err := s.API.PutRetentionPolicy(ctx, &cloudwatchlogs.PutRetentionPolicyInput{LogGroupName: aws.String(group), RetentionInDays: aws.Int32(s.RetentionDays)}); err != nil {
		log.Printf("[app2it-control-plane] WARNING: couldn't set %d-day retention on %s (grant logs:PutRetentionPolicy): %v", s.RetentionDays, group, err)
	}
}
