package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
)

func TestLogStreamAuthorizationReplayAndLive(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: "dep_logs", ProjectID: "prj_1", CommitSHA: testSHA, Status: models.StatusBuilding}); err != nil {
		t.Fatal(err)
	}
	b := logger.NewBroker(4, 1024, 4)
	defer b.Close()
	b.Publish("prj_1/dep_logs", "build", "first")
	b.Publish("prj_1/dep_logs", "build", "second")
	server := httptest.NewServer(NewHandler(f.st, nil, "http://git.test", WithLogs(b)))
	defer server.Close()
	path := server.URL + "/api/projects/demo/deployments/dep_logs/logs"
	for _, token := range []string{f.other, ""} {
		req, _ := http.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 && resp.StatusCode != 401 {
			t.Fatalf("unauthorized stream status %d", resp.StatusCode)
		}
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(requestCtx, "GET", path, nil)
	req.Header.Set("Authorization", "Bearer "+f.owner)
	req.Header.Set("Last-Event-ID", b.Cursor(1))
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(resp.Status)
	}
	scanner := bufio.NewScanner(resp.Body)
	next := func() logger.Event {
		t.Helper()
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "data: ") {
				var event logger.Event
				if err := json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &event); err != nil {
					t.Fatal(err)
				}
				return event
			}
		}
		t.Fatalf("stream ended: %v", scanner.Err())
		return logger.Event{}
	}
	if event := next(); event.Message != "second" || event.ID != 2 {
		t.Fatalf("replay=%+v", event)
	}
	b.Publish("prj_1/dep_logs", "build", "third")
	if event := next(); event.Message != "third" || event.ID != 3 {
		t.Fatalf("live=%+v", event)
	}
	b.Close()
	for scanner.Scan() {
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(fmt.Errorf("shutdown stream: %w", err))
	}
}
