package logger

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
)

type fakeGroups map[string]bool

func (f fakeGroups) DeleteLogGroup(_ context.Context, in *cloudwatchlogs.DeleteLogGroupInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.DeleteLogGroupOutput, error) {
	if !f[aws.ToString(in.LogGroupName)] {
		return nil, &types.ResourceNotFoundException{}
	}
	delete(f, aws.ToString(in.LogGroupName))
	return &cloudwatchlogs.DeleteLogGroupOutput{}, nil
}

func TestLogGroupsDelete(t *testing.T) {
	groups := fakeGroups{"/aws/lambda/web/app2it-prj-1": true, "/aws/lambda/web/app2it-prj-2": true}
	l := &LogGroups{API: groups}
	if err := l.Delete(context.Background(), "app2it-prj-1"); err != nil {
		t.Fatal(err)
	}
	if groups["/aws/lambda/web/app2it-prj-1"] || !groups["/aws/lambda/web/app2it-prj-2"] {
		t.Fatalf("groups = %v", groups)
	}
}
