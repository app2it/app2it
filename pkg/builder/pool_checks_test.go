package builder

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/checks"
	"github.com/app2it/app2it/pkg/models"
)

type fixedScanner struct {
	findings []models.CheckFinding
	calls    int
}

func (s *fixedScanner) Scan(context.Context, string) ([]models.CheckFinding, error) {
	s.calls++
	return s.findings, nil
}

var plantedSecret = []models.CheckFinding{{File: "server.js", Line: 1, Rule: "generic-api-key"}}

func withChecks(f *poolFixture, secrets, signIn checks.Mode, scanner checks.Scanner) {
	f.pool.Checks = &checks.Checker{Policy: checks.Policy{Secrets: secrets, Dependencies: checks.Off, SignIn: signIn, Owner: checks.Off}, Scanner: scanner, Store: f.st}
}

func TestPoolBlocksBeforeRunningAnyBuildStep(t *testing.T) {
	f := newPool(t, nodeApp)
	withChecks(f, checks.Block, checks.Off, &fixedScanner{findings: plantedSecret})
	rel := &fakeReleaser{}
	f.pool.Releaser = rel
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusChecksFailed {
		t.Fatalf("status = %s (%s)", d.Status, d.ErrorMessage)
	}
	f.exe.mu.Lock()
	builds := len(f.exe.builds)
	f.exe.mu.Unlock()
	if builds != 0 {
		t.Error("a build step ran after a blocking check")
	}
	if len(d.Checks) != 1 || d.Checks[0].Result != models.CheckBlocked || d.Checks[0].Findings[0].File != "server.js" {
		t.Errorf("checks = %+v", d.Checks)
	}
	if !strings.Contains(d.BuildLog, "# check failed: secrets") || !strings.Contains(d.BuildLog, "server.js:1") {
		t.Errorf("log = %s", d.BuildLog)
	}
	events, err := f.st.ListAuditEvents(context.Background(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Action != models.AuditDeployChecksFailed || events[0].Detail["checks"] != "secrets" {
		t.Errorf("audit = %+v", events)
	}
}

func TestPoolReportModeContinues(t *testing.T) {
	f := newPool(t, nodeApp)
	withChecks(f, checks.Report, checks.Off, &fixedScanner{findings: plantedSecret})
	f.pool.Releaser = &fakeReleaser{}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	if d.Status != models.StatusReady {
		t.Fatalf("status = %s (%s)", d.Status, d.ErrorMessage)
	}
	if len(d.Checks) != 1 || d.Checks[0].Result != models.CheckFailed {
		t.Errorf("checks = %+v", d.Checks)
	}
	if !strings.Contains(d.BuildLog, "# check warning (not blocking): secrets") {
		t.Errorf("log = %s", d.BuildLog)
	}
}

func TestPoolOverrideRunsPastBlockAndKeepsResults(t *testing.T) {
	f := newPool(t, nodeApp)
	withChecks(f, checks.Block, checks.Off, &fixedScanner{findings: plantedSecret})
	f.pool.Releaser = &fakeReleaser{}
	f.start(t)
	d := &models.Deployment{ID: "dep_1", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
		Trigger: models.TriggerManual, Status: models.StatusQueued, CreatedAt: time.Now(), ChecksOverride: "false positive in a test key"}
	if err := f.st.CreateDeployment(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	got := f.waitFor(t, "dep_1")
	if got.Status != models.StatusReady {
		t.Fatalf("status = %s (%s)", got.Status, got.ErrorMessage)
	}
	if got.Checks[0].Result != models.CheckFailed {
		t.Errorf("result = %+v", got.Checks[0])
	}
	if !strings.Contains(got.BuildLog, "overridden by a platform admin: false positive") {
		t.Errorf("log = %s", got.BuildLog)
	}
}

func TestPoolRollbackSkipsChecks(t *testing.T) {
	f := newPool(t, nodeApp)
	scanner := &fixedScanner{}
	withChecks(f, checks.Block, checks.Off, scanner)
	f.pool.Releaser = &fakeReleaser{}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	if d := f.waitFor(t, "dep_1"); d.Status != models.StatusReady {
		t.Fatalf("first = %+v", d)
	}
	// The source would now fail, and a rollback must still work.
	f.pool.Checks.Policy.SignIn = checks.Block
	scanner.findings = plantedSecret
	calls := scanner.calls
	f.queueRollback(t, "dep_2", "dep_1")
	f.pool.Notify()
	d := f.waitFor(t, "dep_2")
	if d.Status != models.StatusReady {
		t.Fatalf("rollback = %s (%s)", d.Status, d.ErrorMessage)
	}
	if scanner.calls != calls || len(d.Checks) != 0 {
		t.Errorf("rollback ran checks: calls %d, checks %+v", scanner.calls-calls, d.Checks)
	}
}

func TestPoolPromotionCannotPassTheSignInCheck(t *testing.T) {
	f := newPool(t, nodeApp)
	withChecks(f, checks.Off, checks.Block, nil)
	f.pool.Releaser = &fakeReleaser{}
	f.start(t)
	next := &models.Deployment{ID: "dep_1", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
		Trigger: models.TriggerManual, Status: models.StatusQueued, CreatedAt: time.Now(), Target: models.TargetNext}
	if err := f.st.CreateDeployment(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	if d := f.waitFor(t, "dep_1"); d.Status != models.StatusReady {
		t.Fatalf("next host deploy should pass: %s (%s)", d.Status, d.ErrorMessage)
	}
	promote := &models.Deployment{ID: "dep_2", ProjectID: "prj_1", CommitSHA: strings.Repeat("a", 40), Branch: "main",
		Trigger: models.TriggerPromote, Status: models.StatusQueued, CreatedAt: time.Now().Add(time.Second), Target: models.TargetLive, SourceDeploymentID: "dep_1"}
	if err := f.st.CreateDeployment(context.Background(), promote); err != nil {
		t.Fatal(err)
	}
	f.pool.Notify()
	d := f.waitFor(t, "dep_2")
	if d.Status != models.StatusChecksFailed {
		t.Fatalf("promotion = %s (%s)", d.Status, d.ErrorMessage)
	}
	if !strings.Contains(d.BuildLog, "app2it protect on") {
		t.Errorf("log = %s", d.BuildLog)
	}
}

type fixedPackages struct {
	findings []models.CheckFinding
	got      []checks.Packages
}

func (s *fixedPackages) ScanPackages(_ context.Context, p checks.Packages) (*checks.PackageReport, error) {
	s.got = append(s.got, p)
	return &checks.PackageReport{Findings: s.findings, DatabaseTime: time.Now()}, nil
}

func TestPoolStopsAMaliciousPackageBeforeInstall(t *testing.T) {
	files := map[string]string{"package-lock.json": `{"lockfileVersion":3}`}
	for name, body := range nodeApp {
		files[name] = body
	}
	f := newPool(t, files)
	scanner := &fixedPackages{findings: []models.CheckFinding{{File: "package-lock.json", Package: "evil", Version: "1.0.0", Rule: "MAL-2026-1", Severity: "malicious"}}}
	f.pool.Checks = &checks.Checker{Policy: checks.Policy{Secrets: checks.Off, Dependencies: checks.Block, SignIn: checks.Off, Owner: checks.Off}, Packages: scanner, Store: f.st}
	f.pool.Releaser = &fakeReleaser{}
	f.start(t)
	f.queue(t, "dep_1", models.TriggerPush, time.Now())
	f.pool.Notify()
	d := f.waitFor(t, "dep_1")
	f.exe.mu.Lock()
	builds := len(f.exe.builds)
	f.exe.mu.Unlock()
	if d.Status != models.StatusChecksFailed || builds != 0 {
		t.Fatalf("status = %s (%s), %d builds", d.Status, d.ErrorMessage, builds)
	}
	if len(scanner.got) != 1 || scanner.got[0].File != "package-lock.json" {
		t.Errorf("scanned %+v", scanner.got)
	}
	if !strings.Contains(d.BuildLog, "# check failed: dependencies: evil 1.0.0 is a known malicious package (MAL-2026-1)") {
		t.Errorf("log = %s", d.BuildLog)
	}
	if len(d.Checks) != 1 || d.Checks[0].Findings[0].Package != "evil" {
		t.Errorf("checks = %+v", d.Checks)
	}
}
