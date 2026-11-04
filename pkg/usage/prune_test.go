package usage

import (
	"context"
	"sync"
	"testing"
	"time"
)

type pruneStore struct {
	mu     sync.Mutex
	before []time.Time
}

func (p *pruneStore) PruneAppVisits(_ context.Context, before time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.before = append(p.before, before)
	return nil
}

func TestPrunerKeeps35DaysAndStops(t *testing.T) {
	st := &pruneStore{}
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	p := &Pruner{Store: st, Interval: time.Hour, Now: func() time.Time { return now }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st.mu.Lock()
		n := len(st.before)
		st.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.before) == 0 || !st.before[0].Equal(now.Add(-35*24*time.Hour)) {
		t.Fatalf("pruned before = %v, want %v", st.before, now.Add(-35*24*time.Hour))
	}
}

func TestPrunerRepeats(t *testing.T) {
	st := &pruneStore{}
	p := &Pruner{Store: st, Interval: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st.mu.Lock()
		n := len(st.before)
		st.mu.Unlock()
		if n >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.before) < 2 {
		t.Fatalf("prunes = %d, want at least 2", len(st.before))
	}
}
