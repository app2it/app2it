package main

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
)

// fakeDeployments returns statuses in order, one per poll, and streams lines.
type fakeDeployments struct {
	mu       sync.Mutex
	statuses []models.DeploymentStatus
	polls    int
	lines    []logger.Event
	failMsg  string
}

func (f *fakeDeployments) GetDeployment(context.Context, string, string) (*models.Deployment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.polls
	if i >= len(f.statuses) {
		i = len(f.statuses) - 1
	}
	f.polls++
	d := &models.Deployment{ID: "dep_1", Status: f.statuses[i]}
	switch d.Status {
	case models.StatusReady:
		d.DeployedURL = "https://demo.example.net"
	case models.StatusFailed:
		d.ErrorMessage = f.failMsg
	}
	return d, nil
}

func (f *fakeDeployments) FollowLogs(ctx context.Context, _, _ string, onLog func(logger.Event) error, _ func()) error {
	for _, e := range f.lines {
		if err := onLog(e); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func fastPoll(t *testing.T) {
	old := statusPoll
	statusPoll = 5 * time.Millisecond
	t.Cleanup(func() { statusPoll = old })
}

func TestWatchAndFollowPlain(t *testing.T) {
	fastPoll(t)
	api := &fakeDeployments{
		statuses: []models.DeploymentStatus{models.StatusQueued, models.StatusQueued, models.StatusBuilding, models.StatusDeploying, models.StatusReady},
		lines:    []logger.Event{{Source: "build", Message: "npm install\n"}, {Source: "runtime", Message: "not shown\n"}},
	}
	events := make(chan progressEvent, 8)
	go watchDeployment(context.Background(), api, "demo", "dep_1", events)
	var out bytes.Buffer
	final, err := followPlain(events, &out)
	if err != nil || final.Status != models.StatusReady {
		t.Fatalf("final = %+v, %v", final, err)
	}
	got := out.String()
	for _, want := range []string{"==> queued", "==> building", "==> deploying", "==> ready", "npm install"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "==> queued") != 1 || strings.Contains(got, "not shown") {
		t.Errorf("repeated states or runtime output:\n%s", got)
	}
	if err := deployOutcome(final); err != nil {
		t.Errorf("outcome: %v", err)
	}
}

func TestWatchReportsFailure(t *testing.T) {
	fastPoll(t)
	api := &fakeDeployments{statuses: []models.DeploymentStatus{models.StatusBuilding, models.StatusFailed}, failMsg: "npm run build exited 1"}
	events := make(chan progressEvent, 8)
	go watchDeployment(context.Background(), api, "demo", "dep_1", events)
	final, err := followPlain(events, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if err := deployOutcome(final); err == nil || !strings.Contains(err.Error(), "npm run build exited 1") {
		t.Errorf("outcome = %v", err)
	}
}

func TestWatchStopsWhenCancelled(t *testing.T) {
	fastPoll(t)
	api := &fakeDeployments{statuses: []models.DeploymentStatus{models.StatusBuilding}}
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan progressEvent, 8)
	go watchDeployment(ctx, api, "demo", "dep_1", events)
	time.AfterFunc(30*time.Millisecond, cancel)
	if _, err := followPlain(events, &bytes.Buffer{}); err != context.Canceled {
		t.Errorf("err = %v, want context.Canceled (detached)", err)
	}
}

func TestProgressModel(t *testing.T) {
	m := newProgressModel("demo", "dep_1", nil)
	step := func(msg tea.Msg) {
		next, _ := m.Update(msg)
		m = next.(progressModel)
	}
	step(eventMsg{dep: &models.Deployment{Status: models.StatusBuilding}})
	step(eventMsg{line: "step one\nstep "})
	step(eventMsg{line: "two\n"})
	view := m.View()
	if !strings.Contains(view, "✓ Queued") || !strings.Contains(view, "step two") || strings.Contains(view, "✓ Building") {
		t.Errorf("building view:\n%s", view)
	}
	step(eventMsg{dep: &models.Deployment{Status: models.StatusFailed}})
	if view := m.View(); !strings.Contains(view, "✗ Building") {
		t.Errorf("failed view should mark the building stage:\n%s", view)
	}

	m = newProgressModel("demo", "dep_1", nil)
	for _, s := range []models.DeploymentStatus{models.StatusQueued, models.StatusDeploying, models.StatusReady} {
		step(eventMsg{dep: &models.Deployment{Status: s}})
	}
	if view := m.View(); strings.Count(view, "✓") != 4 {
		t.Errorf("ready view should check every stage:\n%s", view)
	}

	for i := 0; i < 20; i++ {
		step(eventMsg{line: "line\n"})
	}
	if len(m.lines) != visibleLogLines {
		t.Errorf("kept %d lines", len(m.lines))
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil {
		t.Fatal("q did not quit")
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if !next.(progressModel).detached {
		t.Error("q should detach")
	}
}
