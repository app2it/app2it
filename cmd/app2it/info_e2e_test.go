package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/api"
	"github.com/app2it/app2it/pkg/auth"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func TestInfo(t *testing.T) {
	bin := buildCLI(t)
	ctx := context.Background()
	st := store.NewMemStore()
	ada, token, err := auth.CreateUser(ctx, st, "ada@example.com", "Ada", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "demo", OwnerID: ada.ID}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", api.NewHandler(st, nil, ""))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	linked := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "app2it", server.URL + "/git/demo.git"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = linked
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	check := func(name, out string, parts ...string) {
		t.Helper()
		flat := strings.Join(strings.Fields(out), " ")
		for _, part := range parts {
			if !strings.Contains(flat, part) {
				t.Errorf("%s: missing %q\n%s", name, part, out)
			}
		}
	}

	d := newBuilder(t, bin, server.URL)
	out, err := d.try(linked, "app2it", "info")
	if err == nil {
		t.Error("signed out: want a non-zero exit")
	}
	check("signed out", out, "Instance: "+server.URL, "Signed in: no", "Project: demo", "run `app2it login`")

	d.env = append(d.env, "APP2IT_TOKEN="+token)
	check("nothing deployed", d.run(linked, "app2it", "info"), "Signed in: ada@example.com (", "token from APP2IT_TOKEN",
		"Project: demo (from this folder's Git remote)", "Your role: owner", "URL: not live yet", "Latest deploy: none yet")
	check("no project", d.run(t.TempDir(), "app2it", "info"), "Signed in: ada@example.com", "Project: none")
	check("unknown project", d.run(linked, "app2it", "info", "--project", "other"), "Project: other: not found")

	if err := st.CreateDeployment(ctx, &models.Deployment{ID: "dep_1", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
		Status: models.StatusFailed, CreatedAt: time.Now().Add(-2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	check("deployed", d.run(linked, "app2it", "info"), "Latest deploy: FAILED, main@aaaaaaa, 2h ago")

	d.env = append(d.env, "APP2IT_TOKEN=app2it_expired")
	if out, err = d.try(linked, "app2it", "info"); err == nil {
		t.Error("expired: want a non-zero exit")
	}
	check("expired", out, "Signed in: no", "expired or was revoked")
}
