package models

import (
	"strings"
	"testing"
	"time"
)

func chain(t *testing.T, n int) []*AuditEvent {
	t.Helper()
	var events []*AuditEvent
	var seq int64
	prev := ""
	at := time.Date(2026, 10, 15, 9, 0, 0, 123456789, time.UTC)
	for i := 0; i < n; i++ {
		e := &AuditEvent{ID: "aud_" + string(rune('a'+i)), ActorID: "usr_admin", ActorEmail: "ops@example.com",
			Source: "203.0.113.7", Action: AuditUserDisable, TargetType: "user", TargetID: "usr_x",
			Detail: map[string]string{"reason": "left", "by": "ticket-1"}}
		SealAuditEvent(e, seq, prev, at.Add(time.Duration(i)*time.Second))
		seq, prev = e.Seq, e.Hash
		events = append(events, e)
	}
	return events
}

func TestAuditChainVerifies(t *testing.T) {
	events := chain(t, 3)
	if events[0].Time.Nanosecond()%1000 != 0 {
		t.Error("time not truncated to microseconds")
	}
	last, err := VerifyAuditChain(events, 0, "")
	if err != nil || last != events[2].Hash {
		t.Fatalf("verify: %q %v", last, err)
	}
	// Pages verify on their own, continuing from the previous page.
	if _, err := VerifyAuditChain(events[2:], 2, events[1].Hash); err != nil {
		t.Errorf("second page: %v", err)
	}
}

func TestAuditChainDetectsTampering(t *testing.T) {
	cases := map[string]func([]*AuditEvent) []*AuditEvent{
		"edited detail": func(e []*AuditEvent) []*AuditEvent { e[1].Detail["reason"] = "other"; return e },
		"edited actor":  func(e []*AuditEvent) []*AuditEvent { e[1].ActorEmail = "x@example.com"; return e },
		"removed event": func(e []*AuditEvent) []*AuditEvent { return append(e[:1], e[2:]...) },
		"reordered":     func(e []*AuditEvent) []*AuditEvent { e[1], e[2] = e[2], e[1]; return e },
		"rehashed edit": func(e []*AuditEvent) []*AuditEvent {
			e[1].Action = AuditUserEnable
			e[1].Hash = e[1].ComputeHash() // recomputed, but event 3 still links to the old hash
			return e
		},
		"rewritten time": func(e []*AuditEvent) []*AuditEvent { e[0].Time = e[0].Time.Add(time.Hour); return e },
	}
	for name, tamper := range cases {
		if _, err := VerifyAuditChain(tamper(chain(t, 3)), 0, ""); err == nil {
			t.Errorf("%s: not detected", name)
		}
	}
}

func TestAuditHashIsStableAcrossMapOrder(t *testing.T) {
	a := chain(t, 1)[0]
	b := *a
	b.Detail = map[string]string{"by": "ticket-1", "reason": "left"}
	if a.ComputeHash() != b.ComputeHash() || !strings.HasPrefix(a.Hash, a.ComputeHash()[:8]) {
		t.Error("hash depends on map construction order")
	}
}
