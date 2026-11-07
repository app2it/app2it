package logger

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/smithy-go"
)

// ErrThrottled marks a CloudWatch throttling response: the backend answered,
// so health treats it as reachable rather than degraded.
var ErrThrottled = errors.New("runtime history throttled")

type HistoryAPI interface {
	FilterLogEvents(context.Context, *cloudwatchlogs.FilterLogEventsInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.FilterLogEventsOutput, error)
}
type History struct {
	API             HistoryAPI
	Region, Account string
}

func NewHistory(ctx context.Context, region, account string) (*History, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, err
	}
	return &History{API: cloudwatchlogs.NewFromConfig(cfg), Region: region, Account: account}, nil
}

type HistoryPage struct {
	Events    []Event `json:"events"`
	NextToken string  `json:"next_token,omitempty"`
}

var revisionResource = regexp.MustCompile(`^web-function/(app2?it-[a-zA-Z0-9_-]+)/revision/(rev-[a-zA-Z0-9_-]+)$`)
var logStreamIdentity = regexp.MustCompile(`^\d{4}/\d{2}/\d{2}/([a-zA-Z0-9_-]+)\[(rev-[a-zA-Z0-9_-]+)\][a-zA-Z0-9_-]+$`)

// Read returns one bounded CloudWatch page, filtering every event by exact
// revision identity. Empty pages still carry pagination tokens when AWS has
// more results. Callers must supply a deployment ARN from their authorized store.
func (h *History) Read(ctx context.Context, revisionARN, token string, start time.Time) (*HistoryPage, error) {
	match, err := h.revision(revisionARN)
	if err != nil {
		return nil, err
	}
	if len(token) > 4096 {
		return nil, fmt.Errorf("history cursor exceeds size limit")
	}
	input := &cloudwatchlogs.FilterLogEventsInput{LogGroupName: aws.String("/aws/lambda/web/" + match[1]), Limit: aws.Int32(50)}
	if token != "" {
		input.NextToken = aws.String(token)
	}
	if !start.IsZero() {
		input.StartTime = aws.Int64(start.UnixMilli())
	}
	output, err := h.API.FilterLogEvents(ctx, input)
	if err != nil {
		var missing *cwtypes.ResourceNotFoundException
		// New functions can have no log group until their first invocation.
		if errors.As(err, &missing) {
			return &HistoryPage{Events: []Event{}}, nil
		}
		return nil, fmt.Errorf("read runtime history: %w", err)
	}
	page := &HistoryPage{Events: []Event{}, NextToken: aws.ToString(output.NextToken)}
	for _, event := range output.Events {
		stream := logStreamIdentity.FindStringSubmatch(aws.ToString(event.LogStreamName))
		if len(stream) != 3 || stream[1] != match[1] || stream[2] != match[2] {
			continue
		}
		page.Events = append(page.Events, Event{CloudID: aws.ToString(event.EventId), Time: time.UnixMilli(aws.ToInt64(event.Timestamp)).UTC(), Source: "runtime", Message: aws.ToString(event.Message)})
	}
	return page, nil
}

// revision validates a revision ARN against this history's region and
// account, returning [resource, function, revision].
func (h *History) revision(revisionARN string) ([]string, error) {
	identity, err := arn.Parse(revisionARN)
	if err != nil {
		return nil, fmt.Errorf("invalid revision ARN")
	}
	match := revisionResource.FindStringSubmatch(identity.Resource)
	if identity.Partition != "aws" || identity.Service != "lambda" || identity.Region != h.Region || len(identity.AccountID) != 12 || len(match) != 3 || (h.Account != "" && identity.AccountID != h.Account) {
		return nil, fmt.Errorf("unexpected revision identity")
	}
	return match, nil
}

// Probe reads at most one event from the last five minutes of a revision's
// log group, to show the history backend answers (platform health, D90). A
// group that does not exist yet is not a failure.
func (h *History) Probe(ctx context.Context, revisionARN string) error {
	match, err := h.revision(revisionARN)
	if err != nil {
		return err
	}
	_, err = h.API.FilterLogEvents(ctx, &cloudwatchlogs.FilterLogEventsInput{
		LogGroupName: aws.String("/aws/lambda/web/" + match[1]),
		Limit:        aws.Int32(1),
		StartTime:    aws.Int64(time.Now().Add(-5 * time.Minute).UnixMilli()),
	})
	var missing *cwtypes.ResourceNotFoundException
	if err != nil && !errors.As(err, &missing) {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && apiErr.ErrorCode() == "ThrottlingException" {
			return fmt.Errorf("%w: %v", ErrThrottled, err)
		}
		return fmt.Errorf("read runtime history: %w", err)
	}
	return nil
}
