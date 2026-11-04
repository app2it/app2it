package usage

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

// CloudWatchAPI is the GetMetricData call the adapter needs.
type CloudWatchAPI interface {
	GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, opts ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
}

// QueryError reports a metric query CloudWatch could not answer, so that zero
// traffic is never mistaken for data.
type QueryError struct {
	ID     string
	Status types.StatusCode
}

func (e *QueryError) Error() string { return fmt.Sprintf("metric query %s: %s", e.ID, e.Status) }

// CloudWatch reads Lambda Web Functions metrics (namespace AWS/Lambda/Web).
type CloudWatch struct{ API CloudWatchAPI }

// Fetch issues one paginated GetMetricData request. GetMetricData allows 500
// queries and 100,800 datapoints per call; our 8 queries of at most 30 points
// are far below both, so no batching is needed.
func (c CloudWatch) Fetch(ctx context.Context, function string, from, to time.Time, step time.Duration, qs []Query) (map[string]Series, error) {
	if step < time.Minute || step%time.Minute != 0 {
		return nil, fmt.Errorf("step %v must be a whole number of minutes", step)
	}
	for _, q := range qs {
		if q.Stat != "Sum" && q.Stat != "Maximum" {
			return nil, fmt.Errorf("query %s: unsupported stat %q", q.ID, q.Stat)
		}
	}
	queries := make([]types.MetricDataQuery, 0, len(qs))
	stats := make(map[string]string, len(qs))
	for _, q := range qs {
		stats[q.ID] = q.Stat
		dims := []types.Dimension{{Name: aws.String("FunctionName"), Value: aws.String(function)}}
		if q.Endpoint != "" {
			dims = append(dims, types.Dimension{Name: aws.String("EndpointName"), Value: aws.String(q.Endpoint)})
		}
		queries = append(queries, types.MetricDataQuery{
			Id: aws.String(q.ID),
			MetricStat: &types.MetricStat{
				Metric: &types.Metric{Namespace: aws.String("AWS/Lambda/Web"), MetricName: aws.String(q.Metric), Dimensions: dims},
				Period: aws.Int32(int32(step.Seconds())),
				Stat:   aws.String(q.Stat),
			},
			ReturnData: aws.Bool(true),
		})
	}
	out := map[string]Series{}
	in := &cloudwatch.GetMetricDataInput{MetricDataQueries: queries, StartTime: aws.Time(from), EndTime: aws.Time(to)}
	pager := cloudwatch.NewGetMetricDataPaginator(c.API, in)
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("get metric data: %w", err)
		}
		for _, r := range page.MetricDataResults {
			id := aws.ToString(r.Id)
			if r.StatusCode == types.StatusCodeInternalError || r.StatusCode == types.StatusCodeForbidden {
				return nil, &QueryError{ID: id, Status: r.StatusCode}
			}
			if out[id] == nil {
				out[id] = Series{}
			}
			for i, ts := range r.Timestamps {
				if i >= len(r.Values) {
					break
				}
				k := ts.UTC().Truncate(step)
				if stats[id] == "Maximum" {
					if old, ok := out[id][k]; ok {
						out[id][k] = math.Max(old, r.Values[i])
					} else {
						out[id][k] = r.Values[i]
					}
				} else {
					out[id][k] += r.Values[i]
				}
			}
		}
	}
	return out, nil
}
