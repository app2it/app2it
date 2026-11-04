package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/appit-platform/appit/pkg/deployer"
	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/store"
)

var runtimeStream = regexp.MustCompile(`^\d{4}/\d{2}/\d{2}/([a-zA-Z0-9_-]+)\[(rev-[a-zA-Z0-9_-]+)\][a-zA-Z0-9_-]+$`)

// LogIngestion is the forwarding Lambda's endpoint. LastBatch reports when it
// last accepted runtime events, for platform health (D90).
type LogIngestion struct {
	http.Handler
	last atomic.Int64
}

// LastBatch is the time of the latest accepted batch, or zero.
func (l *LogIngestion) LastBatch() time.Time {
	if n := l.last.Load(); n != 0 {
		return time.Unix(0, n).UTC()
	}
	return time.Time{}
}

// NewLogIngestionHandler requires a dedicated credential even in development.
// Only decoded CloudWatch batches are accepted from the forwarding Lambda.
func NewLogIngestionHandler(st store.Store, b *logger.Broker, token, account, region string) *LogIngestion {
	l := &LogIngestion{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" || account == "" || region == "" || b == nil {
			writeJSON(w, 503, apiError{"log ingestion unavailable"})
			return
		}
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		var batch logger.CloudBatch
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, logger.MaxBatchBytes)).Decode(&batch); err != nil {
			writeJSON(w, 400, apiError{"invalid log batch"})
			return
		}
		if batch.Owner != account {
			writeJSON(w, 403, apiError{"unexpected log account"})
			return
		}
		if batch.MessageType == "CONTROL_MESSAGE" {
			w.WriteHeader(204)
			return
		}
		match := runtimeStream.FindStringSubmatch(batch.LogStream)
		if batch.MessageType != "DATA_MESSAGE" || len(match) != 3 || batch.LogGroup != "/aws/lambda/web/"+match[1] {
			writeJSON(w, 400, apiError{"unmanaged log identity"})
			return
		}
		if len(batch.Events) > 10000 {
			writeJSON(w, 400, apiError{"too many log events"})
			return
		}
		// One indexed lookup per batch (not a scan of every project), and
		// the name must round-trip exactly.
		projectID, ok := deployer.ProjectIDFromFunctionName(match[1])
		if ok {
			project, err := st.GetProjectByID(r.Context(), projectID)
			switch {
			case errors.Is(err, store.ErrNotFound):
				ok = false
			case err != nil:
				writeJSON(w, 500, apiError{"failed to resolve log project"})
				return
			default:
				ok = deployer.FunctionName(project.ID) == match[1]
			}
		}
		if !ok {
			writeJSON(w, 404, apiError{"log project not found"})
			return
		}
		deployments, err := st.ListDeploymentsByProject(r.Context(), projectID)
		if err != nil {
			writeJSON(w, 500, apiError{"failed to resolve log deployment"})
			return
		}
		revisionARN := fmt.Sprintf("arn:aws:lambda:%s:%s:web-function/%s/revision/%s", region, account, match[1], match[2])
		deploymentID := ""
		for _, deployment := range deployments {
			if deployment.FunctionARN == revisionARN {
				deploymentID = deployment.ID
				break
			}
		}
		// The release worker may still be recording the active revision. A retryable
		// response avoids silently losing its first runtime events.
		if deploymentID == "" {
			writeJSON(w, 503, apiError{"log revision not recorded yet"})
			return
		}
		for _, event := range batch.Events {
			if event.ID == "" || len(event.ID) > 128 || event.Timestamp <= 0 || len(event.Message) > 1<<20 || strings.ContainsRune(event.ID, 0) {
				writeJSON(w, 400, apiError{"invalid log event"})
				return
			}
		}
		for _, event := range batch.Events {
			if err := b.PublishEvent(projectID+"/"+deploymentID, logger.Event{CloudID: event.ID, Time: time.UnixMilli(event.Timestamp).UTC(), Source: "runtime", Message: event.Message}); err != nil {
				writeJSON(w, 503, apiError{"log broker unavailable"})
				return
			}
		}
		l.last.Store(time.Now().UnixNano())
		w.WriteHeader(204)
	})
	l.Handler = RequireToken(token, handler)
	return l
}
