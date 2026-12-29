package buildvm

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Hosted builds run in a VM that AWS manages (CodeBuild on Lambda MicroVMs).
// The controller can't connect to it, so the VM fetches its job from a signed
// address and uploads the result to another. The agent runs as root; build
// steps run in a Sandbox that can't see the job, the addresses or the VM's
// credentials. See docs/design/codebuild-builds.md.

// Control is the first line of a hosted job, before the Job header and source
// archive. Only root in the build VM reads it.
type Control struct {
	Marker       string            `json:"marker"` // random; frames the build's log lines
	ResultURL    string            `json:"result_url"`
	ResultFields map[string]string `json:"result_fields"` // signed POST form
}

// Outcome is the JSON after the end marker.
type Outcome struct {
	Error string `json:"error,omitempty"`
}

// StartLine and EndPrefix frame a hosted build's output in the VM's log. The
// start also says that the job is no longer needed at its address.
func StartLine(marker string) string { return marker + " start" }
func EndPrefix(marker string) string { return marker + " end " }

// maxOutcome bounds an error message, which can contain build output.
const maxOutcome = 2000

// SandboxRun runs the job on in, writing the result archive to out. Its error
// text reaches the project's build log.
type SandboxRun func(ctx context.Context, in io.Reader, out, logs io.Writer) error

// RunHosted fetches the job at jobURL, runs it and uploads the compressed result.
func RunHosted(ctx context.Context, jobURL, workDir string, logs io.Writer, run SandboxRun) error {
	body, err := fetchJob(ctx, jobURL, workDir)
	if err != nil {
		return err
	}
	defer body.Close()
	in := bufio.NewReaderSize(body, MaxHeader+1)
	line, err := in.ReadSlice('\n')
	if err != nil {
		return errors.New("invalid hosted build header")
	}
	var control Control
	if json.Unmarshal(line, &control) != nil || control.Marker == "" || control.ResultURL == "" {
		return errors.New("invalid hosted build header")
	}
	out := &lineWriter{w: logs, atStart: true}
	fmt.Fprintln(out, StartLine(control.Marker))
	err = runAndUpload(ctx, in, workDir, control, out, run)
	var o Outcome
	if err != nil {
		o.Error = clip(err.Error())
	}
	report, _ := json.Marshal(o)
	out.endLine()
	fmt.Fprintf(out, "%s%s\n", EndPrefix(control.Marker), report)
	return err
}

func runAndUpload(ctx context.Context, in io.Reader, workDir string, control Control, logs io.Writer, run SandboxRun) error {
	result, err := os.CreateTemp(workDir, "result-") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(result.Name())
	defer result.Close()
	zw, _ := gzip.NewWriterLevel(result, gzip.BestSpeed)
	if err := run(ctx, in, zw, logs); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("compress result: %w", err)
	}
	return retry(ctx, func() (bool, error) { return postResult(ctx, control, result) })
}

// fetchJob downloads the whole job, so that the controller can delete it while
// the build runs. The file has no name: only this process can read it.
func fetchJob(ctx context.Context, url, workDir string) (io.ReadCloser, error) {
	job, err := os.CreateTemp(workDir, "job-") // 0600
	if err != nil {
		return nil, err
	}
	if err := os.Remove(job.Name()); err != nil {
		job.Close()
		return nil, err
	}
	err = retry(ctx, func() (bool, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return false, errors.New("invalid job address")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return true, fmt.Errorf("fetch job: %w", withoutURL(err))
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return resp.StatusCode >= 500, fmt.Errorf("fetch job: HTTP %d", resp.StatusCode)
		}
		if _, err := job.Seek(0, io.SeekStart); err != nil {
			return false, err
		}
		if err := job.Truncate(0); err != nil {
			return false, err
		}
		if _, err := io.Copy(job, resp.Body); err != nil {
			return true, fmt.Errorf("fetch job: %w", withoutURL(err))
		}
		_, err = job.Seek(0, io.SeekStart)
		return false, err
	})
	if err != nil {
		job.Close()
		return nil, err
	}
	return job, nil
}

func postResult(ctx context.Context, control Control, result *os.File) (again bool, err error) {
	size, err := result.Seek(0, io.SeekEnd)
	if err != nil {
		return false, err
	}
	if _, err := result.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	for k, v := range control.ResultFields {
		if err := mw.WriteField(k, v); err != nil {
			return false, err
		}
	}
	if _, err := mw.CreateFormFile("file", "result"); err != nil { // S3 needs the file last
		return false, err
	}
	head := form.Len()
	if err := mw.Close(); err != nil {
		return false, err
	}
	raw := form.Bytes()
	body := io.MultiReader(bytes.NewReader(raw[:head]), result, bytes.NewReader(raw[head:]))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, control.ResultURL, io.NopCloser(body))
	if err != nil {
		return false, errors.New("invalid result address")
	}
	req.ContentLength = int64(len(raw)) + size
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return true, fmt.Errorf("upload result: %w", withoutURL(err))
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	switch {
	case resp.StatusCode/100 == 2:
		return false, nil
	case bytes.Contains(answer, []byte("EntityTooLarge")):
		return false, errors.New("the build's output is too large to upload")
	}
	return resp.StatusCode >= 500, fmt.Errorf("upload result: HTTP %d", resp.StatusCode)
}

// withoutURL drops the address from an HTTP client error: it is signed, and
// the error reaches the build log.
func withoutURL(err error) error {
	var ue interface{ Unwrap() error }
	if errors.As(err, &ue) && ue.Unwrap() != nil {
		return ue.Unwrap()
	}
	return errors.New("request failed")
}

func retry(ctx context.Context, fn func() (again bool, err error)) error {
	for attempt := 1; ; attempt++ {
		again, err := fn()
		if err == nil || !again || attempt == 4 {
			return err
		}
		if wait(ctx, time.Duration(attempt)*time.Second) != nil {
			return err
		}
	}
}

// clip makes an error one bounded line.
func clip(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "?")), " ")
	if len(s) > maxOutcome {
		s = strings.ToValidUTF8(s[:maxOutcome], "") + "..."
	}
	return s
}

// lineWriter knows whether the last write ended a line, so a marker always
// starts one.
type lineWriter struct {
	mu      sync.Mutex
	w       io.Writer
	atStart bool
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(p) > 0 {
		l.atStart = p[len(p)-1] == '\n'
	}
	return l.w.Write(p)
}

func (l *lineWriter) endLine() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.atStart {
		_, _ = l.w.Write([]byte("\n"))
		l.atStart = true
	}
}

// CheckSandbox runs inside the sandbox, before any build step. It fails when
// an address that must be blocked accepts a connection. The public address
// must work, or blocked addresses would prove nothing.
func CheckSandbox(ctx context.Context, public string, blocked []string) error {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	if err := retry(ctx, func() (bool, error) {
		conn, err := dialer.DialContext(ctx, "tcp", public)
		if err != nil {
			return true, fmt.Errorf("the build VM can't reach %s: %w", public, err)
		}
		return false, conn.Close()
	}); err != nil {
		return err
	}
	dialer.Timeout = 2 * time.Second
	errs := make([]error, len(blocked))
	var wg sync.WaitGroup
	for i, address := range blocked {
		wg.Go(func() {
			if conn, err := dialer.DialContext(ctx, "tcp", address); err == nil {
				conn.Close()
				errs[i] = fmt.Errorf("%s is reachable from the build", address)
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("build isolation check failed: %w", err)
	}
	return ctx.Err()
}
