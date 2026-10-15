package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
)

type historyCounter struct{ calls int }

func (f *historyCounter) FilterLogEvents(context.Context, *cloudwatchlogs.FilterLogEventsInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.FilterLogEventsOutput, error) {
	f.calls++
	return &cloudwatchlogs.FilterLogEventsOutput{}, nil
}
func TestHistoryAuthorizesBeforeCloudWatchQuery(t *testing.T) {
	f := newFixture(t, nil)
	if err := f.st.CreateDeployment(context.Background(), &models.Deployment{ID: "dep_history", ProjectID: "prj_1", Status: models.StatusReady, FunctionARN: "arn:aws:lambda:us-east-1:123456789012:web-function/appit-prj-1/revision/rev-test"}); err != nil {
		t.Fatal(err)
	}
	backend := &historyCounter{}
	h := NewHandler(f.st, nil, "http://git.test", WithLogHistory(&logger.History{API: backend, Region: "us-east-1"}))
	path := "/api/projects/demo/deployments/dep_history/logs/history"
	if got := do(withToken(h, f.other), http.MethodGet, path, ""); got.Code != 404 || backend.calls != 0 {
		t.Fatal("unauthorized history queried")
	}
	if got := do(withToken(h, f.owner), http.MethodGet, path, ""); got.Code != 200 || backend.calls != 1 {
		t.Fatal(got.Code, got.Body.String())
	}
}
