package auditexport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
)

type memSink struct {
	got   []*models.AuditEvent
	fail  int // fail this many Puts first
	calls int
}

func (m *memSink) Put(_ context.Context, events []*models.AuditEvent) error {
	m.calls++
	if m.fail > 0 {
		m.fail--
		return errors.New("sink down")
	}
	m.got = append(m.got, events...)
	return nil
}

func appendEvents(t *testing.T, st store.Store, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		counter++
		ev := &models.AuditEvent{ID: fmt.Sprintf("aud_%d", counter), ActorID: "usr_a", Action: models.AuditProjectCreate}
		if err := st.AppendAuditEvent(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
}

var counter int // unique audit event IDs across tests

func TestExportInOrderOnceWithRetry(t *testing.T) {
	st := store.NewMemStore()
	ctx := context.Background()
	appendEvents(t, st, 7)
	sink := &memSink{fail: 1}
	e := &Exporter{Store: st, Sink: sink, Batch: 3}

	if _, err := e.Pass(ctx); err == nil {
		t.Fatal("a failing sink did not report an error")
	}
	n, err := e.Pass(ctx)
	if err != nil || n != 7 || len(sink.got) != 7 {
		t.Fatalf("after retry: sent %d, got %d, %v", n, len(sink.got), err)
	}
	if _, err := models.VerifyAuditChain(sink.got, 0, ""); err != nil {
		t.Fatalf("exported events are not the intact, ordered log: %v", err)
	}
	// Nothing new: nothing sent.
	if n, _ := e.Pass(ctx); n != 0 {
		t.Fatalf("second pass resent %d events", n)
	}
	appendEvents(t, st, 2)
	if n, _ := e.Pass(ctx); n != 2 || sink.got[8].Seq != 9 {
		t.Fatalf("incremental pass: %d, last seq %d", n, sink.got[len(sink.got)-1].Seq)
	}
	// The cursor is bookkeeping, not an audited action.
	if events, _ := st.ListAuditEvents(ctx, 0, 100); len(events) != 9 {
		t.Fatalf("the export wrote %d audit events", len(events)-9)
	}
}

type fakeCW struct {
	streams int
	puts    []*cloudwatchlogs.PutLogEventsInput
}

func (f *fakeCW) CreateLogStream(_ context.Context, _ *cloudwatchlogs.CreateLogStreamInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogStreamOutput, error) {
	f.streams++
	if f.streams > 1 {
		return nil, &types.ResourceAlreadyExistsException{Message: aws.String("exists")}
	}
	return &cloudwatchlogs.CreateLogStreamOutput{}, nil
}

func (f *fakeCW) PutLogEvents(_ context.Context, in *cloudwatchlogs.PutLogEventsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutLogEventsOutput, error) {
	f.puts = append(f.puts, in)
	return &cloudwatchlogs.PutLogEventsOutput{}, nil
}

func TestCloudWatchSink(t *testing.T) {
	st := store.NewMemStore()
	appendEvents(t, st, 3)
	events, _ := st.ListAuditEvents(context.Background(), 0, 10)
	api := &fakeCW{}
	sink := &CloudWatch{API: api, Group: "/appit/dev/audit"}
	if err := sink.Put(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	// A restarted exporter finds the stream already there.
	if err := (&CloudWatch{API: api, Group: "/appit/dev/audit"}).Put(context.Background(), events[:1]); err != nil {
		t.Fatalf("existing stream: %v", err)
	}
	in := api.puts[0]
	if aws.ToString(in.LogGroupName) != "/appit/dev/audit" || aws.ToString(in.LogStreamName) != "audit" || len(in.LogEvents) != 3 {
		t.Fatalf("put = %+v", in)
	}
	var back models.AuditEvent
	if err := json.Unmarshal([]byte(aws.ToString(in.LogEvents[2].Message)), &back); err != nil || back.Seq != 3 || back.Hash != events[2].Hash {
		t.Fatalf("exported line = %s", aws.ToString(in.LogEvents[2].Message))
	}
}
