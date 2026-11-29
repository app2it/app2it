// Package lambdaruntime implements the small Runtime API loop shared by
// private integration runners and the CloudWatch subscription forwarder.
package lambdaruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

type Handler func(context.Context, json.RawMessage) (any, error)

// Run handles invocations sequentially until cancellation. The long poll has
// no timeout; each handler inherits the invocation's actual deadline.
func Run(ctx context.Context, endpoint string, handler Handler) error {
	client := &http.Client{}
	base := "http://" + endpoint + "/2018-06-01/runtime/invocation/"
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"next", nil)
		if err != nil {
			return err
		}
		response, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("next invocation: %w", err)
		}
		event, readErr := io.ReadAll(io.LimitReader(response.Body, (6<<20)+1))
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("runtime next: HTTP %d", response.StatusCode)
		}
		if readErr != nil {
			return readErr
		}
		id := response.Header.Get("Lambda-Runtime-Aws-Request-Id")
		deadlineMS, err := strconv.ParseInt(response.Header.Get("Lambda-Runtime-Deadline-Ms"), 10, 64)
		if id == "" || err != nil {
			return fmt.Errorf("runtime omitted invocation id or deadline")
		}
		invokeCtx, cancel := context.WithDeadline(ctx, time.UnixMilli(deadlineMS))
		result, invokeErr := handler(invokeCtx, event)
		cancel()
		suffix := "response"
		if invokeErr != nil {
			suffix = "error"
			result = map[string]string{"errorType": "App2it.Invocation", "errorMessage": invokeErr.Error()}
		}
		body, err := json.Marshal(result)
		if err != nil {
			return fmt.Errorf("marshal invocation response: %w", err)
		}
		postCtx, cancelPost := context.WithTimeout(ctx, 10*time.Second)
		post, err := http.NewRequestWithContext(postCtx, http.MethodPost, base+id+"/"+suffix, bytes.NewReader(body))
		if err != nil {
			cancelPost()
			return err
		}
		post.Header.Set("Content-Type", "application/json")
		post.Header.Set("Lambda-Runtime-Invocation-Id", response.Header.Get("Lambda-Runtime-Invocation-Id"))
		sent, err := client.Do(post)
		if err != nil {
			cancelPost()
			return fmt.Errorf("send invocation response: %w", err)
		}
		sent.Body.Close()
		cancelPost()
		if sent.StatusCode != http.StatusAccepted {
			return fmt.Errorf("runtime response: HTTP %d", sent.StatusCode)
		}
	}
}
