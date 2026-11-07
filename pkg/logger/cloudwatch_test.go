package logger

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func encoded(data []byte) []byte {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	writer.Write(data)
	writer.Close()
	body, _ := json.Marshal(map[string]any{"awslogs": map[string]string{"data": base64.StdEncoding.EncodeToString(compressed.Bytes())}})
	return body
}
func TestDecodeCloudWatchLimits(t *testing.T) {
	batch := CloudBatch{MessageType: "DATA_MESSAGE", Owner: "123", LogGroup: "group", LogStream: "stream", Events: []CloudEvent{{ID: "event", Timestamp: 1, Message: "hello"}}}
	data, _ := json.Marshal(batch)
	decoded, err := DecodeCloudWatch(encoded(data))
	if err != nil || decoded.Events[0].Message != "hello" {
		t.Fatalf("batch=%+v err=%v", decoded, err)
	}
	for _, payload := range [][]byte{[]byte("invalid"), []byte(`{"awslogs":{"data":"!!"}}`), encoded([]byte(`{"messageType":"INVALID"}`)), encoded(bytes.Repeat([]byte("x"), MaxBatchBytes+1))} {
		if _, err := DecodeCloudWatch(payload); err == nil {
			t.Fatal("invalid or oversized payload accepted")
		}
	}
}
func TestForwarderHTTPSAuthAndFailures(t *testing.T) {
	status := 204
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-App2it-Internal-Token") != "dedicated" {
			t.Error("missing credential")
		}
		var batch CloudBatch
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			t.Error(err)
		}
		if batch.Owner != "123" {
			t.Error("unexpected batch")
		}
		w.WriteHeader(status)
	}))
	defer server.Close()
	batch, _ := json.Marshal(CloudBatch{MessageType: "DATA_MESSAGE", Owner: "123"})
	f := &Forwarder{URL: server.URL, Token: "dedicated", Account: "123", HTTP: server.Client()}
	if _, err := f.Handle(context.Background(), encoded(batch)); err != nil {
		t.Fatal(err)
	}
	status = 503
	if _, err := f.Handle(context.Background(), encoded(batch)); err == nil {
		t.Fatal("delivery failure acknowledged")
	}
	f.URL = "http://example.test"
	if _, err := f.Handle(context.Background(), encoded(batch)); err == nil {
		t.Fatal("insecure endpoint accepted")
	}
	f.URL = server.URL
	f.Account = "other"
	if _, err := f.Handle(context.Background(), encoded(batch)); err == nil {
		t.Fatal("wrong owner forwarded")
	}
}
func TestRuntimeDeduplicationAndTimestamp(t *testing.T) {
	b := NewBroker(1, 1024, 4)
	defer b.Close()
	event := Event{CloudID: "duplicate", Source: "runtime", Message: "once"}
	b.PublishEvent("project", event)
	b.PublishEvent("project", event)
	replay, _, cancel, err := b.Subscribe("project", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if len(replay) != 1 || replay[0].CloudID != "duplicate" {
		t.Fatal(replay)
	}
	if err := b.PublishEvent("project", Event{CloudID: strings.Repeat("x", 129)}); err == nil {
		t.Fatal("oversized ID accepted")
	}
}
