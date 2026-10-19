package auditexport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"

	"github.com/appit-platform/appit/pkg/models"
)

// CloudWatchAPI is the part of the CloudWatch Logs client the sink uses.
type CloudWatchAPI interface {
	CreateLogStream(ctx context.Context, in *cloudwatchlogs.CreateLogStreamInput, opts ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogStreamOutput, error)
	PutLogEvents(ctx context.Context, in *cloudwatchlogs.PutLogEventsInput, opts ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutLogEventsOutput, error)
}

// CloudWatch writes each event as one JSON line (the full event, hash chain
// included, so the export can be verified on its own) to a log stream.
type CloudWatch struct {
	API    CloudWatchAPI
	Group  string
	Stream string // default "audit"
	ready  bool
}

func (c *CloudWatch) stream() string {
	if c.Stream == "" {
		return "audit"
	}
	return c.Stream
}

func (c *CloudWatch) Put(ctx context.Context, events []*models.AuditEvent) error {
	if !c.ready {
		_, err := c.API.CreateLogStream(ctx, &cloudwatchlogs.CreateLogStreamInput{LogGroupName: aws.String(c.Group), LogStreamName: aws.String(c.stream())})
		var exists *types.ResourceAlreadyExistsException
		if err != nil && !errors.As(err, &exists) {
			return fmt.Errorf("create log stream: %w", err)
		}
		c.ready = true
	}
	// The ingestion time, not the event's, is the CloudWatch timestamp:
	// CloudWatch rejects events older than 14 days, and an installation may
	// turn export on later. The JSON keeps the original time.
	now := time.Now().UnixMilli()
	logEvents := make([]types.InputLogEvent, 0, len(events))
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		logEvents = append(logEvents, types.InputLogEvent{Message: aws.String(string(line)), Timestamp: aws.Int64(now)})
	}
	out, err := c.API.PutLogEvents(ctx, &cloudwatchlogs.PutLogEventsInput{LogGroupName: aws.String(c.Group),
		LogStreamName: aws.String(c.stream()), LogEvents: logEvents})
	if err != nil {
		return fmt.Errorf("put log events: %w", err)
	}
	if r := out.RejectedLogEventsInfo; r != nil {
		return fmt.Errorf("CloudWatch rejected audit events (%+v)", *r)
	}
	return nil
}
