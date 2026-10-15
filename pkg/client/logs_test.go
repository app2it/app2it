package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/logger"
)

func TestFollowLogsReconnectCursorAndCancel(t *testing.T) {
	var calls atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing authentication")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, "id: epoch:1\nevent: log\ndata: {\"id\":1,\"source\":\"build\",\"message\":\"first\"}\n\n")
			return
		}
		if r.Header.Get("Last-Event-ID") != "epoch:1" {
			t.Error("missing reconnect cursor")
		}
		fmt.Fprint(w, "event: gap\ndata: {}\n\nid: newer:2\nevent: log\ndata: {\"id\":2,\"message\":\"second\"}\n\n")
	}))
	defer server.Close()
	c := &Client{BaseURL: server.URL, Token: "secret", HTTP: &http.Client{Timeout: time.Millisecond}}
	var messages []string
	gaps := 0
	err := c.FollowLogs(ctx, "demo", "dep", func(event logger.Event) error {
		messages = append(messages, event.Message)
		if len(messages) == 2 {
			cancel()
		}
		return nil
	}, func() { gaps++ })
	if !errors.Is(err, context.Canceled) || strings.Join(messages, ",") != "first,second" || gaps != 1 {
		t.Fatalf("err=%v messages=%v gaps=%d", err, messages, gaps)
	}
}
func TestLogStreamPermanentErrors(t *testing.T) {
	for _, status := range []int{401, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
			defer server.Close()
			c := &Client{BaseURL: server.URL}
			if err := c.FollowLogs(context.Background(), "demo", "dep", nil, nil); err == nil {
				t.Fatal("ignored HTTP error")
			}
		})
	}
}
func TestLogParserStopsOnOutputError(t *testing.T) {
	stop := errors.New("output failed")
	cursor := "previous"
	err := readLogStream(strings.NewReader("id: next\nevent: log\ndata: {\"message\":\"x\"}\n\n"), &cursor, func(logger.Event) error { return stop }, nil)
	if !errors.Is(err, stop) || cursor != "previous" {
		t.Fatalf("err=%v cursor=%s", err, cursor)
	}
}

func TestRuntimeHistoryAcceptsEscapedLogPage(t *testing.T) {
	message := strings.Repeat("\x00", 200000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(logger.HistoryPage{Events: []logger.Event{{Message: message}}, NextToken: "next"})
	}))
	defer server.Close()
	page, err := (&Client{BaseURL: server.URL}).RuntimeHistory(context.Background(), "demo", "dep", "")
	if err != nil || len(page.Events) != 1 || page.Events[0].Message != message || page.NextToken != "next" {
		t.Fatalf("large history failed: %v", err)
	}
}
