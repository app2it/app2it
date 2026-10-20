package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/auth"
	"github.com/appit-platform/appit/pkg/logger"
	"github.com/appit-platform/appit/pkg/models"
)

func TestLogStreamAuthorizationReplayAndLive(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: "dep_logs", ProjectID: "prj_1", CommitSHA: testSHA, Status: models.StatusBuilding}); err != nil {
		t.Fatal(err)
	}
	b := logger.NewBroker(4, 1024, 4)
	defer b.Close()
	b.Publish("prj_1/dep_logs", "build", "first")
	b.Publish("prj_1/dep_logs", "build", "second")
	server := httptest.NewServer(NewHandler(f.st, nil, "http://git.test", WithLogs(b)))
	defer server.Close()
	path := server.URL + "/api/projects/demo/deployments/dep_logs/logs"
	for _, token := range []string{f.other, ""} {
		req, _ := http.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 && resp.StatusCode != 401 {
			t.Fatalf("unauthorized stream status %d", resp.StatusCode)
		}
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(requestCtx, "GET", path, nil)
	req.Header.Set("Authorization", "Bearer "+f.owner)
	req.Header.Set("Last-Event-ID", b.Cursor(1))
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(resp.Status)
	}
	scanner := bufio.NewScanner(resp.Body)
	next := func() logger.Event {
		t.Helper()
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "data: ") {
				var event logger.Event
				if err := json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &event); err != nil {
					t.Fatal(err)
				}
				return event
			}
		}
		t.Fatalf("stream ended: %v", scanner.Err())
		return logger.Event{}
	}
	if event := next(); event.Message != "second" || event.ID != 2 {
		t.Fatalf("replay=%+v", event)
	}
	b.Publish("prj_1/dep_logs", "build", "third")
	if event := next(); event.Message != "third" || event.ID != 3 {
		t.Fatalf("live=%+v", event)
	}
	b.Close()
	for scanner.Scan() {
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(fmt.Errorf("shutdown stream: %w", err))
	}
}

func TestBrowserLogStreamRevalidates(t *testing.T) {
	for _, cause := range []string{"logout", "disabled", "idle", "absolute", "access"} {
		for _, quiet := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/quiet=%v", cause, quiet), func(t *testing.T) {
				f := newFixture(t, nil)
				ctx := context.Background()
				u, _, err := auth.Authenticate(ctx, f.st, f.owner)
				if err != nil {
					t.Fatal(err)
				}
				if cause == "access" {
					u, _, err = auth.Authenticate(ctx, f.st, f.other)
					if err != nil {
						t.Fatal(err)
					}
					if err := f.st.CreateTeam(ctx, &models.Team{ID: "team_logs", OrgID: models.DefaultOrgID, Slug: "logs", Name: "Logs"}, &models.AuditEvent{ID: "aud_team", Action: "team.create"}); err != nil {
						t.Fatal(err)
					}
					if err := f.st.SetTeamMember(ctx, "team_logs", u.ID, true, &models.AuditEvent{ID: "aud_member", Action: "team.member.add"}); err != nil {
						t.Fatal(err)
					}
					if err := f.st.SetProjectGrant(ctx, "prj_1", "team_logs", "viewer", &models.AuditEvent{ID: "aud_grant", Action: "project.access"}); err != nil {
						t.Fatal(err)
					}
				}
				b, err := NewBrowserSessions(f.st, BrowserOptions{Enabled: true, PublicURL: "https://api.example.test", IdleTimeout: time.Hour, MaxLifetime: 2 * time.Hour})
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now().UTC().Truncate(time.Microsecond)
				var clock atomic.Int64
				clock.Store(start.UnixMicro())
				b.now = func() time.Time { return time.UnixMicro(clock.Load()) }
				b.streamInterval = 10 * time.Millisecond
				issued := httptest.NewRecorder()
				if err := b.issue(issued, httptest.NewRequest("GET", "/auth/callback", nil), u); err != nil {
					t.Fatal(err)
				}
				var cookie *http.Cookie
				for _, c := range issued.Result().Cookies() {
					if c.Name == browserSessionCookie {
						cookie = c
					}
				}
				if cookie == nil {
					t.Fatal("missing cookie")
				}
				if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: "dep_browser", ProjectID: "prj_1", CommitSHA: testSHA, Status: models.StatusBuilding}); err != nil {
					t.Fatal(err)
				}
				broker := logger.NewBroker(4, 1024, 4)
				defer broker.Close()
				server := httptest.NewServer(NewHandler(f.st, nil, "", WithLogs(broker), WithBrowserSessions(b)))
				defer server.Close()
				requestCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				req, _ := http.NewRequestWithContext(requestCtx, "GET", server.URL+"/api/projects/demo/deployments/dep_browser/logs", nil)
				req.AddCookie(cookie)
				resp, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 {
					t.Fatal(resp.Status)
				}
				reader := bufio.NewReader(resp.Body)
				if line, err := reader.ReadString('\n'); err != nil || line != ": connected\n" {
					t.Fatalf("connect %q: %v", line, err)
				}
				switch cause {
				case "logout":
					logout := httptest.NewRequest("POST", "/auth/logout", nil)
					logout.AddCookie(cookie)
					logout.Header.Set("Origin", "https://api.example.test")
					logout.Header.Set("X-Appit-CSRF", csrfToken(cookie.Value))
					w := httptest.NewRecorder()
					b.Handler().ServeHTTP(w, logout)
					if w.Code != 204 {
						t.Fatalf("logout: %d", w.Code)
					}
				case "disabled":
					if err := f.st.SetUserDisabled(ctx, u.ID, true, &models.AuditEvent{ID: "aud_disabled", Action: models.AuditUserDisable}); err != nil {
						t.Fatal(err)
					}
				case "idle":
					clock.Store(start.Add(time.Hour).UnixMicro())
				case "access":
					if err := f.st.SetProjectGrant(ctx, "prj_1", "team_logs", "", &models.AuditEvent{ID: "aud_revoke", Action: "project.access"}); err != nil {
						t.Fatal(err)
					}
				case "absolute":
					for _, minutes := range []int{59, 118} {
						at := start.Add(time.Duration(minutes) * time.Minute)
						if _, err := f.st.TouchActiveSession(ctx, hashSecret(cookie.Value), at, time.Hour); err != nil {
							t.Fatal(err)
						}
					}
					clock.Store(start.Add(2 * time.Hour).UnixMicro())
				}
				if !quiet {
					broker.Publish("prj_1/dep_browser", "build", "must not disclose")
				}
				rest, err := io.ReadAll(reader)
				if err != nil {
					t.Fatalf("stream did not terminate promptly: %v", err)
				}
				if strings.Contains(string(rest), "must not disclose") {
					t.Fatal("log leaked after access ended")
				}
			})
		}
	}
}
