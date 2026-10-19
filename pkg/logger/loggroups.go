package logger

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
)

// LogGroupsAPI is the part of CloudWatch Logs that LogGroups uses.
type LogGroupsAPI interface {
	DeleteLogGroup(context.Context, *cloudwatchlogs.DeleteLogGroupInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.DeleteLogGroupOutput, error)
}

// LogGroups removes a deleted project's runtime log groups (D62).
type LogGroups struct{ API LogGroupsAPI }

// NewLogGroups returns LogGroups for region.
func NewLogGroups(ctx context.Context, region string) (*LogGroups, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, err
	}
	return &LogGroups{API: cloudwatchlogs.NewFromConfig(cfg)}, nil
}

// Delete removes /aws/lambda/web/<function> and its regional ".local" copy;
// groups that do not exist are skipped.
func (l *LogGroups) Delete(ctx context.Context, function string) error {
	for _, name := range []string{"/aws/lambda/web/" + function, "/aws/lambda/web/" + function + ".local"} {
		_, err := l.API.DeleteLogGroup(ctx, &cloudwatchlogs.DeleteLogGroupInput{LogGroupName: aws.String(name)})
		var missing *types.ResourceNotFoundException
		if err != nil && !errors.As(err, &missing) {
			return fmt.Errorf("delete log group %s: %w", name, err)
		}
	}
	return nil
}
