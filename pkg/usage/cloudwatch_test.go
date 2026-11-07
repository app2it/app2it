package usage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/smithy-go"
)

type fakeCW struct {
	inputs []*cloudwatch.GetMetricDataInput
	pages  []*cloudwatch.GetMetricDataOutput
}

func (f *fakeCW) GetMetricData(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	cp := *in
	f.inputs = append(f.inputs, &cp)
	if len(f.pages) == 0 {
		return nil, errors.New("fakeCW: out of pages")
	}
	out := f.pages[0]
	f.pages = f.pages[1:]
	return out, nil
}

func TestCloudWatchFetchBuildsQueriesAndPages(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	api := &fakeCW{pages: []*cloudwatch.GetMetricDataOutput{
		{NextToken: aws.String("p2"), MetricDataResults: []types.MetricDataResult{{Id: aws.String("req"), Timestamps: []time.Time{h}, Values: []float64{7}}}},
		{MetricDataResults: []types.MetricDataResult{{Id: aws.String("req"), Timestamps: []time.Time{h.Add(-time.Hour)}, Values: []float64{3}}, {Id: aws.String("mem"), Timestamps: []time.Time{h}, Values: []float64{128}}}},
	}}
	got, err := CloudWatch{API: api}.Fetch(context.Background(), "app2it-prj-x", h.Add(-2*time.Hour), h.Add(time.Hour), time.Hour,
		[]Query{{"req", "ExecutedRequests", "production", "Sum"}, {"mem", "EnvironmentMaxMemoryUsage", "", "Maximum"}})
	if err != nil {
		t.Fatal(err)
	}
	if got["req"][h] != 7 || got["req"][h.Add(-time.Hour)] != 3 || got["mem"][h] != 128 {
		t.Fatalf("series = %v", got)
	}
	in := api.inputs[0]
	if len(api.inputs) != 2 || aws.ToString(api.inputs[1].NextToken) != "p2" {
		t.Fatalf("paging: %d calls", len(api.inputs))
	}
	q := in.MetricDataQueries[0]
	if aws.ToString(q.Id) != "req" || aws.ToString(q.MetricStat.Metric.Namespace) != "AWS/Lambda/Web" ||
		aws.ToString(q.MetricStat.Metric.MetricName) != "ExecutedRequests" || aws.ToInt32(q.MetricStat.Period) != 3600 ||
		aws.ToString(q.MetricStat.Stat) != "Sum" || len(q.MetricStat.Metric.Dimensions) != 2 {
		t.Fatalf("query = %+v", q)
	}
	if d := in.MetricDataQueries[1].MetricStat.Metric.Dimensions; len(d) != 1 || aws.ToString(d[0].Name) != "FunctionName" || aws.ToString(d[0].Value) != "app2it-prj-x" {
		t.Fatalf("function-level dims = %+v", d)
	}
	if !aws.ToTime(in.StartTime).Equal(h.Add(-2*time.Hour)) || !aws.ToTime(in.EndTime).Equal(h.Add(time.Hour)) {
		t.Fatalf("times = %v %v", in.StartTime, in.EndTime)
	}
}

func TestCloudWatchMaximumTakesMaxAndToleratesShortValues(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	api := &fakeCW{pages: []*cloudwatch.GetMetricDataOutput{
		{MetricDataResults: []types.MetricDataResult{{Id: aws.String("mem"), Timestamps: []time.Time{h, h.Add(time.Minute), h.Add(2 * time.Minute)}, Values: []float64{100, 90}}}},
	}}
	got, err := CloudWatch{API: api}.Fetch(context.Background(), "f", h, h.Add(time.Hour), time.Hour,
		[]Query{{"mem", "EnvironmentMaxMemoryUsage", "", "Maximum"}})
	if err != nil {
		t.Fatal(err)
	}
	if got["mem"][h] != 100 || len(got["mem"]) != 1 {
		t.Fatalf("series = %v", got)
	}
}

func TestCloudWatchFailedQueryFails(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	for _, sc := range []types.StatusCode{types.StatusCodeInternalError, types.StatusCodeForbidden} {
		api := &fakeCW{pages: []*cloudwatch.GetMetricDataOutput{{MetricDataResults: []types.MetricDataResult{{Id: aws.String("req"), StatusCode: sc}}}}}
		_, err := CloudWatch{API: api}.Fetch(context.Background(), "f", h, h.Add(time.Hour), time.Hour, []Query{{"req", "ExecutedRequests", "production", "Sum"}})
		var qe *QueryError
		if !errors.As(err, &qe) || qe.ID != "req" || qe.Status != sc {
			t.Fatalf("%s: err = %v", sc, err)
		}
	}
}

func TestCloudWatchRejectsBadStepAndStat(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	q := []Query{{"req", "ExecutedRequests", "", "Sum"}}
	for _, step := range []time.Duration{0, 30 * time.Second, 90 * time.Second} {
		if _, err := (CloudWatch{API: &fakeCW{}}).Fetch(context.Background(), "f", h, h.Add(time.Hour), step, q); err == nil {
			t.Fatalf("step %v accepted", step)
		}
	}
	if _, err := (CloudWatch{API: &fakeCW{}}).Fetch(context.Background(), "f", h, h.Add(time.Hour), time.Hour, []Query{{"x", "M", "", "Average"}}); err == nil {
		t.Fatal("stat Average accepted")
	}
}

type errCW struct{ err error }

func (e errCW) GetMetricData(context.Context, *cloudwatch.GetMetricDataInput, ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	return nil, e.err
}

func TestCloudWatchAPIErrorPassesThrough(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	_, err := CloudWatch{API: errCW{&smithy.GenericAPIError{Code: "AccessDeniedException"}}}.Fetch(context.Background(), "f", h, h.Add(time.Hour), time.Hour, []Query{{"req", "ExecutedRequests", "", "Sum"}})
	var api smithy.APIError
	if !errors.As(err, &api) || api.ErrorCode() != "AccessDeniedException" {
		t.Fatalf("err = %v", err)
	}
}

func TestCloudWatchMaximumMergesAcrossPages(t *testing.T) {
	h := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	api := &fakeCW{pages: []*cloudwatch.GetMetricDataOutput{
		{NextToken: aws.String("p2"), MetricDataResults: []types.MetricDataResult{{Id: aws.String("mem"), Timestamps: []time.Time{h}, Values: []float64{100}}}},
		{MetricDataResults: []types.MetricDataResult{{Id: aws.String("mem"), Timestamps: []time.Time{h}, Values: []float64{80}}}},
	}}
	got, err := CloudWatch{API: api}.Fetch(context.Background(), "f", h, h.Add(time.Hour), time.Hour, []Query{{"mem", "EnvironmentMaxMemoryUsage", "", "Maximum"}})
	if err != nil || got["mem"][h] != 100 {
		t.Fatalf("got %v %v", got, err)
	}
}
