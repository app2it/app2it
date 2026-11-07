package logger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/aws/smithy-go"
)

type fakeHistory struct {
	input  *cloudwatchlogs.FilterLogEventsInput
	output *cloudwatchlogs.FilterLogEventsOutput
	err    error
}

func (f *fakeHistory) FilterLogEvents(_ context.Context, in *cloudwatchlogs.FilterLogEventsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.FilterLogEventsOutput, error) {
	f.input = in
	return f.output, f.err
}

const testRevisionARN = "arn:aws:lambda:us-east-1:123456789012:web-function/app2it-prj-demo/revision/rev-one"

func TestHistoryFiltersExactRevisionAndKeepsCursor(t *testing.T) {
	api := &fakeHistory{output: &cloudwatchlogs.FilterLogEventsOutput{NextToken: aws.String("next"), Events: []types.FilteredLogEvent{
		{EventId: aws.String("good"), LogStreamName: aws.String("2026/10/14/app2it-prj-demo[rev-one]abcd"), Timestamp: aws.Int64(123), Message: aws.String("owned")},
		{LogStreamName: aws.String("2026/10/14/app2it-prj-demo[rev-other]abcd"), Message: aws.String("wrong revision")},
		{LogStreamName: aws.String("2026/10/14/app2it-prj-other[rev-one]abcd"), Message: aws.String("wrong project")},
	}}}
	h := &History{API: api, Region: "us-east-1", Account: "123456789012"}
	page, err := h.Read(context.Background(), testRevisionARN, "cursor", time.UnixMilli(100))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 || page.Events[0].Message != "owned" || page.Events[0].Time.UnixMilli() != 123 || page.NextToken != "next" {
		t.Fatalf("page=%+v", page)
	}
	if aws.ToString(api.input.LogGroupName) != "/aws/lambda/web/app2it-prj-demo" || aws.ToString(api.input.NextToken) != "cursor" || aws.ToInt64(api.input.StartTime) != 100 || aws.ToInt32(api.input.Limit) != 50 {
		t.Fatal(api.input)
	}
	api.output.Events = nil
	page, err = h.Read(context.Background(), testRevisionARN, "", time.Time{})
	if err != nil || len(page.Events) != 0 || page.NextToken != "next" {
		t.Fatal("empty page lost cursor")
	}
	api.input = nil
	h.Account = "other"
	if _, err := h.Read(context.Background(), testRevisionARN, "", time.Time{}); err == nil || api.input != nil {
		t.Fatal("wrong-account identity queried")
	}
}
func TestMissingHistoryGroupAndServiceErrors(t *testing.T) {
	api := &fakeHistory{err: &types.ResourceNotFoundException{}}
	h := &History{API: api, Region: "us-east-1"}
	page, err := h.Read(context.Background(), testRevisionARN, "", time.Time{})
	if err != nil || len(page.Events) != 0 {
		t.Fatal(page, err)
	}
	api.err = errors.New("access denied")
	if _, err := h.Read(context.Background(), testRevisionARN, "", time.Time{}); err == nil {
		t.Fatal("service error ignored")
	}
}

func TestProbeReadsOneRecentEvent(t *testing.T) {
	api := &fakeHistory{output: &cloudwatchlogs.FilterLogEventsOutput{}}
	h := &History{API: api, Region: "us-east-1", Account: "123456789012"}
	if err := h.Probe(context.Background(), testRevisionARN); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if aws.ToString(api.input.LogGroupName) != "/aws/lambda/web/app2it-prj-demo" || aws.ToInt32(api.input.Limit) != 1 || api.input.StartTime == nil {
		t.Fatalf("input = %+v", api.input)
	}
	if d := time.Since(time.UnixMilli(aws.ToInt64(api.input.StartTime))); d < 4*time.Minute || d > 6*time.Minute {
		t.Fatalf("window = %s, want about 5m", d)
	}
}

func TestProbeReportsThrottlingAsSentinel(t *testing.T) {
	h := &History{API: &fakeHistory{err: &smithy.GenericAPIError{Code: "ThrottlingException", Message: "Rate exceeded"}}, Region: "us-east-1", Account: "123456789012"}
	if err := h.Probe(context.Background(), testRevisionARN); !errors.Is(err, ErrThrottled) {
		t.Fatalf("err = %v, want ErrThrottled", err)
	}
}

func TestProbeTreatsMissingGroupAsHealthyAndReportsErrors(t *testing.T) {
	h := &History{API: &fakeHistory{err: &types.ResourceNotFoundException{}}, Region: "us-east-1", Account: "123456789012"}
	if err := h.Probe(context.Background(), testRevisionARN); err != nil {
		t.Fatalf("missing group: %v", err)
	}
	h.API = &fakeHistory{err: errors.New("AccessDenied")}
	if err := h.Probe(context.Background(), testRevisionARN); err == nil {
		t.Fatal("want an error")
	}
	if err := h.Probe(context.Background(), "not-an-arn"); err == nil {
		t.Fatal("want an error for a bad ARN")
	}
}
