package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
)

func TestRuntimeIngestionIdentityAuthAndDedup(t *testing.T) {
	f := newFixture(t, nil)
	if err := f.st.CreateDeployment(context.Background(), &models.Deployment{ID: "dep_runtime", ProjectID: "prj_1", Status: models.StatusReady, FunctionARN: "arn:aws:lambda:us-east-1:123456789012:web-function/appit-prj-1/revision/rev-demo"}); err != nil {
		t.Fatal(err)
	}
	b := logger.NewBroker(2, 1024, 4)
	defer b.Close()
	handler := NewLogIngestionHandler(f.st, b, "ingest-token", "123456789012", "us-east-1")
	batch := logger.CloudBatch{MessageType: "DATA_MESSAGE", Owner: "123456789012", LogGroup: "/aws/lambda/web/appit-prj-1", LogStream: "2026/10/14/appit-prj-1[rev-demo]abcdef", Events: []logger.CloudEvent{{ID: "event1", Timestamp: 123, Message: "runtime"}}}
	send := func(token string, batch logger.CloudBatch) int {
		t.Helper()
		data, _ := json.Marshal(batch)
		request := httptest.NewRequest("POST", "/internal/logs", strings.NewReader(string(data)))
		request.Header.Set(InternalTokenHeader, token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	if got := send("", batch); got != http.StatusUnauthorized {
		t.Fatal(got)
	}
	if got := send("ingest-token", batch); got != 204 {
		t.Fatal(got)
	}
	if got := send("ingest-token", batch); got != 204 {
		t.Fatal(got)
	}
	replay, _, cancel, err := b.Subscribe("prj_1/dep_runtime", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if len(replay) != 1 || replay[0].Source != "runtime" || replay[0].Time.UnixMilli() != 123 {
		t.Fatal(replay)
	}
	batch.Owner = "wrong"
	if got := send("ingest-token", batch); got != 403 {
		t.Fatal(got)
	}
	batch.Owner = "123456789012"
	batch.LogGroup = "/aws/lambda/unmanaged"
	if got := send("ingest-token", batch); got != 400 {
		t.Fatal(got)
	}
	batch.LogGroup = "/aws/lambda/web/appit-prj-1"
	batch.LogStream = "2026/10/14/appit-prj-1[rev-unrecorded]abcdef"
	if got := send("ingest-token", batch); got != 503 {
		t.Fatal(got)
	}
}

func TestLogIngestionRecordsLastBatch(t *testing.T) {
	f := newFixture(t, nil)
	if err := f.st.CreateDeployment(context.Background(), &models.Deployment{ID: "dep_runtime", ProjectID: "prj_1", Status: models.StatusReady, FunctionARN: "arn:aws:lambda:us-east-1:123456789012:web-function/appit-prj-1/revision/rev-demo"}); err != nil {
		t.Fatal(err)
	}
	b := logger.NewBroker(2, 1024, 4)
	defer b.Close()
	batch := logger.CloudBatch{MessageType: "DATA_MESSAGE", Owner: "123456789012", LogGroup: "/aws/lambda/web/appit-prj-1", LogStream: "2026/10/14/appit-prj-1[rev-demo]abcdef", Events: []logger.CloudEvent{{ID: "event1", Timestamp: 123, Message: "runtime"}}}
	send := func(h *LogIngestion, batch logger.CloudBatch) int {
		t.Helper()
		data, _ := json.Marshal(batch)
		request := httptest.NewRequest("POST", "/internal/logs", strings.NewReader(string(data)))
		request.Header.Set(InternalTokenHeader, "ingest-token")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		return response.Code
	}

	h := NewLogIngestionHandler(f.st, b, "ingest-token", "123456789012", "us-east-1")
	if !h.LastBatch().IsZero() {
		t.Fatal("last batch set before any batch")
	}
	if got := send(h, batch); got != 204 {
		t.Fatal(got)
	}
	if h.LastBatch().IsZero() {
		t.Fatal("last batch not recorded")
	}

	rejected := NewLogIngestionHandler(f.st, b, "ingest-token", "123456789012", "us-east-1")
	batch.Owner = "wrong"
	if got := send(rejected, batch); got != 403 {
		t.Fatal(got)
	}
	if !rejected.LastBatch().IsZero() {
		t.Fatal("rejected batch recorded")
	}
}
