package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/app2it/app2it/pkg/logger"
	"github.com/app2it/app2it/pkg/models"
)

// deploymentAPI is what watching a deployment needs from the client.
type deploymentAPI interface {
	GetDeployment(ctx context.Context, slug, id string) (*models.Deployment, error)
	FollowLogs(ctx context.Context, slug, id string, onLog func(logger.Event) error, onGap func()) error
}

// progressEvent is one update about a deployment: a new state, a chunk of
// build output, or a fatal watch error.
type progressEvent struct {
	dep  *models.Deployment
	line string
	err  error
}

// statusPoll is how often the deployment's state is re-read.
var statusPoll = 2 * time.Second

func terminal(s models.DeploymentStatus) bool {
	switch s {
	case models.StatusReady, models.StatusFailed, models.StatusChecksFailed, models.StatusSkipped, models.StatusBuilt:
		return true
	}
	return false
}

// watchDeployment streams build output and state changes for id to events
// until the deployment ends or ctx is cancelled, then closes events.
func watchDeployment(parent context.Context, api deploymentAPI, slug, id string, events chan<- progressEvent) {
	ctx, cancel := context.WithCancel(parent)
	var logsDone sync.WaitGroup
	// The log stream may still be sending: stop it and wait before closing.
	defer func() {
		cancel()
		logsDone.Wait()
		close(events)
	}()

	send := func(ev progressEvent) bool {
		select {
		case events <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}
	// Build output is a best-effort live view: the final state comes from polling.
	logsDone.Add(1)
	go func() {
		defer logsDone.Done()
		_ = api.FollowLogs(ctx, slug, id, func(e logger.Event) error {
			if e.Source == "build" {
				send(progressEvent{line: logger.LocalTimes(e.Message, time.Local)})
			}
			return nil
		}, func() {})
	}()

	var last models.DeploymentStatus
	failures := 0
	for {
		reqCtx, done := context.WithTimeout(ctx, 15*time.Second)
		d, err := api.GetDeployment(reqCtx, slug, id)
		done()
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			// Ride out brief API hiccups; give up after about a minute.
			if failures++; failures >= 30 {
				send(progressEvent{err: fmt.Errorf("lost track of deployment %s: %w", id, err)})
				return
			}
		default:
			failures = 0
			if d.Status != last {
				last = d.Status
				if !send(progressEvent{dep: d}) {
					return
				}
			}
			if terminal(d.Status) {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(statusPoll):
		}
	}
}

// deployOutcome turns a finished deployment into the command's result.
func deployOutcome(d *models.Deployment) error {
	switch d.Status {
	case models.StatusReady, models.StatusBuilt:
		return nil
	case models.StatusSkipped:
		return errors.New("superseded by a newer deployment")
	default:
		if d.ErrorMessage != "" {
			return fmt.Errorf("deployment failed: %s", d.ErrorMessage)
		}
		return errors.New("deployment failed")
	}
}

// stages are the steps shown in the progress view, in order.
var stages = []struct {
	status models.DeploymentStatus
	label  string
}{
	{models.StatusQueued, "Queued"},
	{models.StatusBuilding, "Building"},
	{models.StatusDeploying, "Deploying"},
	{models.StatusReady, "Live"},
}

func stageIndex(s models.DeploymentStatus) int {
	for i, st := range stages {
		if st.status == s {
			return i
		}
	}
	if s == models.StatusBuilt {
		return 2 // built, nothing to deploy to
	}
	return -1
}

// followPlain prints progress as lines, for logs and non-terminal output.
func followPlain(events <-chan progressEvent, out io.Writer) (*models.Deployment, error) {
	var final *models.Deployment
	for ev := range events {
		switch {
		case ev.err != nil:
			return final, ev.err
		case ev.dep != nil:
			final = ev.dep
			fmt.Fprintf(out, "==> %s\n", strings.ToLower(string(ev.dep.Status)))
		default:
			fmt.Fprint(out, ev.line)
			if !strings.HasSuffix(ev.line, "\n") {
				fmt.Fprintln(out)
			}
		}
	}
	if final == nil || !terminal(final.Status) {
		return final, context.Canceled
	}
	return final, nil
}

// progressModel is the interactive (Bubbletea) deployment view.
type progressModel struct {
	slug, id string
	events   <-chan progressEvent
	spinner  spinner.Model
	started  time.Time
	dep      *models.Deployment
	reached  int // index of the latest stage seen, -1 before any
	lines    []string
	partial  string
	err      error
	detached bool
	done     bool
}

const visibleLogLines = 8

var (
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
	titleStyle = lipgloss.NewStyle().Bold(true)
)

type eventMsg progressEvent
type eventsClosedMsg struct{}

func newProgressModel(slug, id string, events <-chan progressEvent) progressModel {
	s := spinner.New(spinner.WithSpinner(spinner.Dot))
	return progressModel{slug: slug, id: id, events: events, spinner: s, started: time.Now(), reached: -1}
}

func (m progressModel) next() tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-m.events
		if !ok {
			return eventsClosedMsg{}
		}
		return eventMsg(ev)
	}
}

func (m progressModel) Init() tea.Cmd { return tea.Batch(m.spinner.Tick, m.next()) }

func (m progressModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			m.detached = true
			return m, tea.Quit
		}
	case eventMsg:
		switch {
		case msg.err != nil:
			m.err = msg.err
			m.done = true
			return m, tea.Quit
		case msg.dep != nil:
			m.dep = msg.dep
			// Watching can start after the deployment did.
			if at := msg.dep.CreatedAt; !at.IsZero() && at.Before(m.started) {
				m.started = at
			}
			if i := stageIndex(msg.dep.Status); i >= 0 {
				m.reached = i
			}
		default:
			m.addOutput(msg.line)
		}
		return m, m.next()
	case eventsClosedMsg:
		m.done = true
		return m, tea.Quit
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

// addOutput keeps the last visibleLogLines complete lines of build output.
func (m *progressModel) addOutput(chunk string) {
	text := m.partial + chunk
	parts := strings.Split(text, "\n")
	m.partial = parts[len(parts)-1]
	for _, l := range parts[:len(parts)-1] {
		if l = strings.TrimRight(l, "\r"); strings.TrimSpace(l) != "" {
			m.lines = append(m.lines, l)
		}
	}
	if len(m.lines) > visibleLogLines {
		m.lines = m.lines[len(m.lines)-visibleLogLines:]
	}
}

func (m progressModel) View() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n\n", titleStyle.Render("Deploying "+m.slug), dimStyle.Render(m.id))
	current := m.reached
	failed := m.dep != nil && (m.dep.Status == models.StatusFailed || m.dep.Status == models.StatusChecksFailed || m.dep.Status == models.StatusSkipped)
	finished := m.dep != nil && terminal(m.dep.Status) && !failed
	for i, st := range stages {
		var mark string
		switch {
		case i < current || (i == current && finished):
			mark = okStyle.Render("✓")
		case (i == current || (current < 0 && i == 0)) && failed:
			mark = errStyle.Render("✗")
		case i == current || (current < 0 && i == 0):
			mark = m.spinner.View()
		default:
			mark = dimStyle.Render("·")
		}
		fmt.Fprintf(&b, "  %s %s\n", mark, st.label)
	}
	fmt.Fprintf(&b, "\n%s\n", dimStyle.Render(fmt.Sprintf("  %s elapsed · q to detach", time.Since(m.started).Round(time.Second))))
	for _, l := range m.lines {
		if len(l) > 120 {
			l = l[:117] + "..."
		}
		fmt.Fprintf(&b, "  %s\n", dimStyle.Render("│ "+l))
	}
	return b.String()
}
