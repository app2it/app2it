package builder

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/dbprov"
	"github.com/app2it/app2it/pkg/jobs"
	"github.com/app2it/app2it/pkg/models"
)

func TestPlanTasks(t *testing.T) {
	ok := models.TaskSpec{Name: "migrate", Trigger: "deploy", Path: "/tasks/migrate"}
	tasks, err := PlanTasks([]models.TaskSpec{ok, {Name: "seed", Trigger: "deploy", Path: "/tasks/seed", Timeout: "4m"}}, nil)
	if err != nil || len(tasks) != 2 || tasks[0].TimeoutSeconds != 60 || tasks[1].TimeoutSeconds != 240 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	// Manual tasks have their own limit and don't count toward the deploy's.
	backfill := models.TaskSpec{Name: "backfill", Trigger: "manual", Path: "/tasks/backfill", Timeout: "15m", Progress: true}
	tasks, err = PlanTasks([]models.TaskSpec{ok, backfill}, nil)
	if err != nil || len(tasks) != 2 || tasks[1].TimeoutSeconds != 900 || !tasks[1].Progress || tasks[1].Trigger != "manual" {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	with := func(change func(*models.TaskSpec)) []models.TaskSpec {
		s := ok
		change(&s)
		return []models.TaskSpec{s}
	}
	for name, c := range map[string]struct {
		specs []models.TaskSpec
		want  string
	}{
		"name":          {with(func(s *models.TaskSpec) { s.Name = "Migrate" }), "task name"},
		"repeated":      {[]models.TaskSpec{ok, ok}, "differ from every other"},
		"job's name":    {with(func(s *models.TaskSpec) { s.Name = "sync" }), "differ from every other"},
		"no trigger":    {with(func(s *models.TaskSpec) { s.Trigger = "" }), `must be "deploy" or "manual"`},
		"path":          {with(func(s *models.TaskSpec) { s.Path = "//evil.example" }), "absolute path"},
		"timeout":       {with(func(s *models.TaskSpec) { s.Timeout = "6m" }), "between 1s and 5m"},
		"manual limit":  {with(func(s *models.TaskSpec) { s.Trigger, s.Timeout = "manual", "16m" }), "between 1s and 15m"},
		"total timeout": {[]models.TaskSpec{{Name: "a", Trigger: "deploy", Path: "/a", Timeout: "3m"}, {Name: "b", Trigger: "deploy", Path: "/b", Timeout: "3m"}}, "add up to 6m0s"},
		"too many":      {make([]models.TaskSpec, MaxTasks+1), "at most 10"},
	} {
		if _, err := PlanTasks(c.specs, []models.Job{{Name: "sync"}}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

const taskManifest = "[[tasks]]\nname = \"migrate\"\ntrigger = \"deploy\"\npath = \"/tasks/migrate\"\ntimeout = \"2m\"\n"

func taskPool(t *testing.T) (*poolFixture, *fakeReleaser) {
	files := map[string]string{"app2it.toml": taskManifest}
	for k, v := range nodeApp {
		files[k] = v
	}
	f := newPool(t, files)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	f.pool.JobKeys = &jobs.Keys{Store: f.st}
	f.pool.Tasks = &jobs.Tasks{Store: f.st, Keys: f.pool.JobKeys}
	return f, rel
}

func TestPoolGivesTasksToReleasesThatGoLive(t *testing.T) {
	ctx := context.Background()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	f, rel := taskPool(t)
	if _, err := f.st.TouchPreview(ctx, "prj_1", "demo", "b", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.start(t)
	deploy := func(id string, dep models.Deployment) *models.Deployment {
		t.Helper()
		dep.ID, dep.ProjectID, dep.CommitSHA, dep.Status, dep.CreatedAt = id, "prj_1", strings.Repeat("a", 40), models.StatusQueued, time.Now()
		if err := f.st.CreateDeployment(ctx, &dep); err != nil {
			t.Fatal(err)
		}
		f.pool.Notify()
		return f.waitFor(t, id)
	}
	deploy("dep_live", models.Deployment{Trigger: models.TriggerPush, Branch: "main"})
	deploy("dep_next", models.Deployment{Trigger: models.TriggerPush, Branch: "main", Target: models.TargetNext})
	preview := deploy("dep_preview", models.Deployment{Trigger: models.TriggerPush, Branch: "b", Target: models.TargetPreview})
	deploy("dep_promote", models.Deployment{Trigger: models.TriggerPromote, SourceDeploymentID: "dep_next"})
	deploy("dep_rollback", models.Deployment{Trigger: models.TriggerRollback, SourceDeploymentID: "dep_live"})
	if !strings.Contains(preview.BuildLog, "not running deploy tasks") {
		t.Errorf("preview log = %s", preview.BuildLog)
	}
	for _, r := range rel.reqs {
		want := r.DeploymentID == "dep_live" || r.DeploymentID == "dep_next"
		if (r.Tasks != nil) != want {
			t.Errorf("%s: has tasks = %v", r.DeploymentID, r.Tasks != nil)
		}
		if want && r.TimeoutSeconds != 120 {
			t.Errorf("%s: request limit = %d", r.DeploymentID, r.TimeoutSeconds)
		}
	}
	if len(rel.reqs) != 5 {
		t.Fatalf("%d releases", len(rel.reqs))
	}
	if err := rel.reqs[0].Tasks(ctx, "next", srv.URL); err != nil || calls.Load() != 1 {
		t.Fatalf("task = %v after %d calls", err, calls.Load())
	}
}

func TestPoolKeepsManualTasksWithoutRunningThem(t *testing.T) {
	files := map[string]string{"app2it.toml": "[[tasks]]\nname = \"backfill\"\ntrigger = \"manual\"\npath = \"/tasks/backfill\"\ntimeout = \"10m\"\nprogress = true\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	f := newPool(t, files)
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	f.pool.JobKeys = &jobs.Keys{Store: f.st}
	f.pool.Tasks = &jobs.Tasks{Store: f.st, Keys: f.pool.JobKeys}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.waitFor(t, "dep_1")
	if err := f.st.CreateDeployment(context.Background(), &models.Deployment{ID: "dep_2", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40),
		Trigger: models.TriggerRollback, Status: models.StatusQueued, SourceDeploymentID: "dep_1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	f.waitFor(t, "dep_2")
	if len(rel.reqs) != 2 {
		t.Fatalf("%d releases", len(rel.reqs))
	}
	for i, id := range []string{"dep_1", "dep_2"} {
		d, err := f.st.GetDeploymentByID(context.Background(), id)
		if err != nil || d.Status != models.StatusReady || len(d.DeclaredTasks) != 1 || d.DeclaredTasks[0].Name != "backfill" || !d.DeclaredTasks[0].Progress {
			t.Errorf("%s = %+v, %v", id, d, err)
		}
		if r := rel.reqs[i]; r.Tasks != nil || r.TimeoutSeconds != 600 {
			t.Errorf("%s: runs tasks = %v, request limit %d", id, r.Tasks != nil, r.TimeoutSeconds)
		}
	}
}

func TestPoolRefusesTasksItCannotRun(t *testing.T) {
	f, _ := taskPool(t)
	f.pool.Tasks = nil
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	if d := f.waitFor(t, "dep_1"); d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "declares tasks") {
		t.Fatalf("deployment = %+v", d)
	}
	static := newPool(t, map[string]string{"index.html": "<h1>hi</h1>", "app2it.toml": taskManifest})
	static.start(t)
	static.queue(t, "dep_1", models.TriggerPush, time.Now())
	if d := static.waitFor(t, "dep_1"); d.Status != models.StatusFailed || !strings.Contains(d.ErrorMessage, "static site") {
		t.Fatalf("static deployment = %+v", d)
	}
}

func TestARollbackThatRebuildsRunsNoTasks(t *testing.T) {
	f, _ := taskPool(t)
	art := &Artifact{Plan: &Plan{Tasks: []models.Task{{Name: "migrate", Trigger: "deploy", TimeoutSeconds: 60}}}}
	var log strings.Builder
	if got := f.pool.deployTasks(&models.Deployment{Trigger: models.TriggerRollback}, art, &log); got != nil || !strings.Contains(log.String(), "a rollback doesn't run deploy tasks") {
		t.Fatalf("tasks = %+v, log %q", got, log.String())
	}
}

func TestPoolGivesPreviewsTheirOwnDatabase(t *testing.T) {
	for name, c := range map[string]struct {
		manifest string
		own      bool
	}{
		"by default":                {"[database]\nenabled = true\n", true},
		"made with the CLI":         {"", true},
		"sharing is asked for":      {"[database]\nenabled = true\npreview = \"shared\"\n", false},
		"no database, nothing made": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			files := map[string]string{"app2it.toml": c.manifest + taskManifest}
			for k, v := range nodeApp {
				files[k] = v
			}
			f := newPool(t, files)
			rel, dbs := &fakeReleaser{}, &fakeDatabases{}
			f.pool.Releaser, f.pool.Databases = rel, dbs
			f.pool.JobKeys = &jobs.Keys{Store: f.st}
			f.pool.Tasks = &jobs.Tasks{Store: f.st, Keys: f.pool.JobKeys}
			if name == "made with the CLI" {
				p, _ := f.st.GetProjectByID(ctx, "prj_1")
				if _, _, err := dbprov.Ensure(ctx, f.st, dbs, p); err != nil {
					t.Fatal(err)
				}
			}
			production := dbs.creates
			if _, err := f.st.TouchPreview(ctx, "prj_1", "demo", "b", time.Now()); err != nil {
				t.Fatal(err)
			}
			f.start(t)
			var last *models.Deployment
			for _, id := range []string{"dep_1", "dep_2"} {
				if err := f.st.CreateDeployment(ctx, &models.Deployment{ID: id, ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "b",
					Trigger: models.TriggerPush, Target: models.TargetPreview, Status: models.StatusQueued, CreatedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
				f.pool.Notify()
				if last = f.waitFor(t, id); last.Status != models.StatusReady {
					t.Fatalf("%s: %s", id, last.BuildLog)
				}
			}
			pv, err := f.st.GetPreview(ctx, "prj_1", "b")
			if err != nil {
				t.Fatal(err)
			}
			env := rel.reqs[1].Env
			if env[PreviewEnv] != "b" {
				t.Errorf("%s = %q", PreviewEnv, env[PreviewEnv])
			}
			if (rel.reqs[1].Tasks != nil) != c.own {
				t.Errorf("has tasks = %v", rel.reqs[1].Tasks != nil)
			}
			switch {
			case c.own:
				if env["DATABASE_URL"] != "postgres://pv/b" || dbs.previews != 1 || dbs.creates != production || pv.Database != models.PreviewDatabaseOwn {
					t.Errorf("url %q, %d preview and %d production databases, recorded %q", env["DATABASE_URL"], dbs.previews, dbs.creates, pv.Database)
				}
			case c.manifest != "":
				if !strings.Contains(env["DATABASE_URL"], "app2it_prj_1") || dbs.previews != 0 || pv.Database != models.PreviewDatabaseProduction ||
					!strings.Contains(last.BuildLog, "uses the production database") {
					t.Errorf("url %q, %d preview databases, recorded %q", env["DATABASE_URL"], dbs.previews, pv.Database)
				}
			default:
				if env["DATABASE_URL"] != "" || dbs.previews+dbs.creates != 0 || pv.Database != "" {
					t.Errorf("url %q, recorded %q", env["DATABASE_URL"], pv.Database)
				}
			}
		})
	}
}

func TestLiveReleasesAreNotToldTheyArePreviews(t *testing.T) {
	f, rel := taskPool(t)
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.waitFor(t, "dep_1")
	if _, set := rel.reqs[0].Env[PreviewEnv]; set {
		t.Fatal("a live release has APP2IT_PREVIEW")
	}
}

func TestDetectChecksThePreviewSetting(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"index.html": "hi", "app2it.toml": "[database]\nenabled = true\npreview = \"copy\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Detect(dir); err == nil || !strings.Contains(err.Error(), `preview is "copy"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestPoolMakesNoDatabaseForARemovedPreview(t *testing.T) {
	files := map[string]string{"app2it.toml": "[database]\nenabled = true\n"}
	for k, v := range nodeApp {
		files[k] = v
	}
	f := newPool(t, files)
	dbs := &fakeDatabases{}
	f.pool.Releaser, f.pool.Databases = &fakeReleaser{}, dbs
	f.start(t)
	if err := f.st.CreateDeployment(context.Background(), &models.Deployment{ID: "dep_1", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "gone",
		Trigger: models.TriggerManual, Target: models.TargetPreview, Status: models.StatusQueued, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	if d := f.waitFor(t, "dep_1"); d.Status != models.StatusFailed || dbs.previews != 0 {
		t.Fatalf("%s, made %d databases: %s", d.Status, dbs.previews, d.ErrorMessage)
	}
}
