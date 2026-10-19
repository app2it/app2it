// Package auditexport copies the audit log to the customer's log store
// (CloudWatch Logs), so it can be retained, searched and fed to a SIEM
// outside appit (DECISIONS.md D38). Events are exported in sequence order,
// at least once: the cursor advances only after the sink accepted a batch.
package auditexport

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

// Sink receives audit events in ascending sequence order.
type Sink interface {
	Put(ctx context.Context, events []*models.AuditEvent) error
}

// Exporter copies new audit events to a sink.
type Exporter struct {
	Store    store.Store
	Sink     Sink
	Interval time.Duration // between passes; default 30s
	Batch    int           // events per Put; default 500
}

// cursor is the sequence number of the last exported event.
func (e *Exporter) cursor(ctx context.Context) (int64, error) {
	v, err := e.Store.GetSetting(ctx, models.SettingAuditExportSeq)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(v, 10, 64)
}

// Pass exports every event after the cursor and returns how many it sent.
func (e *Exporter) Pass(ctx context.Context) (int, error) {
	batch := e.Batch
	if batch <= 0 {
		batch = 500
	}
	after, err := e.cursor(ctx)
	if err != nil {
		return 0, fmt.Errorf("read export cursor: %w", err)
	}
	sent := 0
	for {
		events, err := e.Store.ListAuditEvents(ctx, after, batch)
		if err != nil {
			return sent, fmt.Errorf("read audit events: %w", err)
		}
		if len(events) == 0 {
			return sent, nil
		}
		if err := e.Sink.Put(ctx, events); err != nil {
			return sent, fmt.Errorf("export audit events %d-%d: %w", events[0].Seq, events[len(events)-1].Seq, err)
		}
		after = events[len(events)-1].Seq
		if err := e.Store.SetSetting(ctx, models.SettingAuditExportSeq, strconv.FormatInt(after, 10), nil); err != nil {
			return sent, fmt.Errorf("save export cursor: %w", err)
		}
		sent += len(events)
		if len(events) < batch {
			return sent, nil
		}
	}
}

// Run exports until ctx ends, logging failures and retrying next pass.
func (e *Exporter) Run(ctx context.Context) {
	interval := e.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	for {
		if n, err := e.Pass(ctx); err != nil {
			log.Printf("[auditexport] %v (exported %d this pass; retrying)", err, n)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}
