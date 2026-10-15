package lambdaruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInvocationProtocol(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprint(fails), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			posted := make(chan string, 1)
			next := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/2018-06-01/runtime/invocation/next" {
					next++
					if next > 1 {
						<-r.Context().Done()
						return
					}
					w.Header().Set("Lambda-Runtime-Aws-Request-Id", "event-1")
					w.Header().Set("Lambda-Runtime-Invocation-Id", "attempt-1")
					w.Header().Set("Lambda-Runtime-Deadline-Ms", fmt.Sprint(time.Now().Add(time.Minute).UnixMilli()))
					fmt.Fprint(w, `{"value":1}`)
					return
				}
				if r.Header.Get("Lambda-Runtime-Invocation-Id") != "attempt-1" {
					t.Error("attempt id not echoed")
				}
				body, _ := io.ReadAll(r.Body)
				if fails && !strings.Contains(string(body), "handler failed") {
					t.Error("error body omitted reason")
				}
				if !fails && string(body) != `{"ok":true}` {
					t.Errorf("response=%s", body)
				}
				w.WriteHeader(http.StatusAccepted)
				posted <- r.URL.Path
			}))
			defer server.Close()
			done := make(chan error, 1)
			go func() {
				done <- Run(ctx, strings.TrimPrefix(server.URL, "http://"), func(ctx context.Context, event json.RawMessage) (any, error) {
					if _, ok := ctx.Deadline(); !ok {
						t.Error("handler has no deadline")
					}
					if string(event) != `{"value":1}` {
						t.Error("wrong event")
					}
					if fails {
						return nil, errors.New("handler failed")
					}
					return map[string]bool{"ok": true}, nil
				})
			}()
			select {
			case path := <-posted:
				suffix := "response"
				if fails {
					suffix = "error"
				}
				if path != "/2018-06-01/runtime/invocation/event-1/"+suffix {
					t.Errorf("path=%s", path)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no runtime response")
			}
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("runtime did not stop")
			}
		})
	}
}
