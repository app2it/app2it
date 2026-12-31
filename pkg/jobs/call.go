package jobs

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Direct readdresses a call from a public URL to the app's own endpoint
// ("" is the live one) and signs it, so it skips the edge: its sign-in and its
// 60-second limit.
type Direct func(ctx context.Context, projectID, endpoint string, req *http.Request) error

// call is one signed POST to a project's app.
type call struct {
	ProjectID, Endpoint string
	Base                string // the release's public or private URL
	Secret, Name, Path  string
	Timeout             time.Duration
	At                  time.Time // when it is signed
}

// post makes the call and waits for the whole answer, of which it keeps the
// first keep bytes, as text that is safe to store.
func post(ctx context.Context, client *http.Client, direct Direct, c call, keep int) (status int, answer string, took time.Duration, err error) {
	out := &output{max: keep}
	status, took, err = send(ctx, client, direct, c, out)
	answer, _ = out.kept()
	return status, strings.TrimSpace(answer), took, err
}

// send makes the call and passes the answer to out as it arrives.
func send(ctx context.Context, client *http.Client, direct Direct, c call, out *output) (status int, took time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.Base, "/")+c.Path, nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set(JobHeader, c.Name)
	req.Header.Set(SignatureHeader, Sign(c.Secret, c.At, c.Name, c.Path))
	req.Header.Set("User-Agent", "app2it-jobs")
	if direct != nil {
		if err := direct(ctx, c.ProjectID, c.Endpoint, req); err != nil {
			return 0, 0, err
		}
	}
	limited := http.Client{}
	if client != nil {
		limited = *client
	}
	limited.Timeout = c.Timeout
	limited.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	started := time.Now()
	resp, err := limited.Do(req)
	if err != nil {
		return 0, time.Since(started), err
	}
	defer resp.Body.Close()
	_, err = io.Copy(out, resp.Body)
	out.Close()
	if err != nil {
		err = fmt.Errorf("the answer stopped early: %w", err)
	}
	return resp.StatusCode, time.Since(started), err
}
