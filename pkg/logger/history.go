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
)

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

var revisionResource = regexp.MustCompile(`^web-function/(appit-[a-zA-Z0-9_-]+)/revision/(rev-[a-zA-Z0-9_-]+)$`)
var logStreamIdentity = regexp.MustCompile(`^\d{4}/\d{2}/\d{2}/([a-zA-Z0-9_-]+)\[(rev-[a-zA-Z0-9_-]+)\][a-zA-Z0-9_-]+$`)

// Read returns one bounded CloudWatch page, filtering every event by exact
// revision identity. Empty pages still carry pagination tokens when AWS has
// more results. Callers must supply a deployment ARN from their authorized store.
func (h *History) Read(ctx context.Context, revisionARN, token string, start time.Time) (*HistoryPage, error) {
	identity, err := arn.Parse(revisionARN)
	if err != nil {
		return nil, fmt.Errorf("invalid revision ARN")
	}
	match := revisionResource.FindStringSubmatch(identity.Resource)
	if identity.Partition != "aws" || identity.Service != "lambda" || identity.Region != h.Region || len(identity.AccountID) != 12 || len(match) != 3 || (h.Account != "" && identity.AccountID != h.Account) {
		return nil, fmt.Errorf("unexpected revision identity")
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
