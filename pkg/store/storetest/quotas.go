package storetest

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

func intp(v int) *int { return &v }

func wantQuota(t *testing.T, err error, kind models.QuotaKind, what string) {
	t.Helper()
	var qe *models.QuotaError
	if !errors.As(err, &qe) || qe.Kind != kind {
		t.Fatalf("%s: err = %v, want a %s quota error", what, err, kind)
	}
}

func mustCreateOrg(t *testing.T, s store.Store, id, slug string) {
	t.Helper()
	if err := s.CreateOrg(ctx, &models.Organization{ID: id, Slug: slug, Name: slug}, event(models.AuditOrgCreate, "org", id)); err != nil {
		t.Fatal(err)
	}
}

func setOrgQuota(t *testing.T, s store.Store, orgID string, set func(q *models.OrgQuota)) {
	t.Helper()
	q, err := s.GetOrgQuota(ctx, orgID)
	if err != nil {
		t.Fatal(err)
	}
	set(q)
	if err := s.SetOrgQuota(ctx, q, event(models.AuditQuotaOrg, "org", orgID)); err != nil {
		t.Fatal(err)
	}
}

func createOwned(s store.Store, id, orgID, ownerID string) error {
	return s.CreateProject(ctx, &models.Project{ID: id, Slug: id, Name: id, OrgID: orgID, OwnerID: ownerID})
}

func testQuotaSettings(t *testing.T, s store.Store) {
	d, err := s.GetQuotaDefaults(ctx)
	if err != nil || d != models.DefaultQuotas {
		t.Fatalf("defaults = %+v, %v; want the default values", d, err)
	}
	d.OrgProjects = models.Unlimited
	if err := s.SetQuotaDefaults(ctx, d, event(models.AuditQuotaDefaults, "quota", "defaults")); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetQuotaDefaults(ctx); got.OrgProjects != models.Unlimited {
		t.Fatalf("defaults after set = %+v", got)
	}
	bad := d
	bad.UserProjects = models.Unlimited
	if err := s.SetQuotaDefaults(ctx, bad, event(models.AuditQuotaDefaults, "quota", "defaults")); err == nil {
		t.Fatal("per-user projects cannot be unlimited")
	}

	mustCreateOrg(t, s, "org_pay", "payments")
	q, err := s.GetOrgQuota(ctx, "org_pay")
	if err != nil || q.Ceilings.OrgProjects != nil || q.Limits.OrgBuilds != nil {
		t.Fatalf("new org quota = %+v, %v; want everything inherited", q, err)
	}
	_, err = s.GetOrgQuota(ctx, "org_none")
	wantErr(t, err, store.ErrNotFound, "unknown org")
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) {
		q.Ceilings.OrgBuilds = intp(8)
		q.Limits.OrgBuilds = intp(3)
		q.Limits.UserProjects = intp(4)
	})
	q, _ = s.GetOrgQuota(ctx, "org_pay")
	if *q.Ceilings.OrgBuilds != 8 || *q.Limits.OrgBuilds != 3 || *q.Limits.UserProjects != 4 || q.Ceilings.OrgProjects != nil || q.UpdatedAt.IsZero() {
		t.Fatalf("org quota after set = %+v", q)
	}
	q.Limits.ProjectBuilds = intp(models.Unlimited)
	if err := s.SetOrgQuota(ctx, q, event(models.AuditQuotaOrg, "org", "org_pay")); err == nil {
		t.Fatal("per-project builds cannot be unlimited")
	}

	mustCreateUser(t, s, "usr_1", "ada@example.com")
	if err := s.SetMemberQuota(ctx, "org_pay", "usr_1", intp(7), event(models.AuditQuotaMember, "user", "usr_1")); err != nil {
		t.Fatal(err)
	}
	ms, err := s.ListMemberQuotas(ctx, "org_pay")
	if err != nil || len(ms) != 1 || ms[0].UserID != "usr_1" || ms[0].Email != "ada@example.com" || ms[0].Projects != 7 {
		t.Fatalf("member quotas = %+v, %v", ms, err)
	}
	wantErr(t, s.SetMemberQuota(ctx, "org_pay", "usr_none", intp(1), event(models.AuditQuotaMember, "user", "usr_none")), store.ErrNotFound, "unknown user")
	if err := s.SetMemberQuota(ctx, "org_pay", "usr_1", nil, event(models.AuditQuotaMember, "user", "usr_1")); err != nil {
		t.Fatal(err)
	}
	if ms, _ := s.ListMemberQuotas(ctx, "org_pay"); len(ms) != 0 {
		t.Fatalf("member quota after clearing = %+v", ms)
	}

	events, err := s.ListAuditEvents(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var quotaEvents int
	for _, ev := range events {
		switch ev.Action {
		case models.AuditQuotaDefaults, models.AuditQuotaOrg, models.AuditQuotaMember:
			quotaEvents++
		}
	}
	if quotaEvents != 4 {
		t.Fatalf("quota audit events = %d, want 4 (rejected edits are not recorded)", quotaEvents)
	}
}

func testProjectQuotas(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	mustCreateOrg(t, s, "org_pay", "payments")
	mustCreateOrg(t, s, "org_ops", "operations")

	// Organization total: 3, owner limit within it: 2.
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) {
		q.Limits.OrgProjects = intp(3)
		q.Limits.UserProjects = intp(2)
	})
	for _, id := range []string{"a1", "a2"} {
		if err := createOwned(s, id, "org_pay", "usr_1"); err != nil {
			t.Fatal(err)
		}
	}
	err := createOwned(s, "a3", "org_pay", "usr_1")
	wantQuota(t, err, models.QuotaUserProjects, "owner at limit")
	if qe := err.(*models.QuotaError); qe.Limit != 2 || qe.Used != 2 || qe.Scope != "ada@example.com" {
		t.Fatalf("quota error = %+v", qe)
	}
	if _, err := s.GetProjectByID(ctx, "a3"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a refused project must not be stored")
	}
	// Ownership in another organization uses a separate allowance.
	if err := createOwned(s, "a-ops", "org_ops", "usr_1"); err != nil {
		t.Fatal(err)
	}
	if err := createOwned(s, "b1", "org_pay", "usr_2"); err != nil {
		t.Fatal(err)
	}
	err = createOwned(s, "b2", "org_pay", "usr_2")
	wantQuota(t, err, models.QuotaOrgProjects, "organization at limit")
	if qe := err.(*models.QuotaError); qe.Scope != "payments" || qe.Limit != 3 || qe.Used != 3 {
		t.Fatalf("quota error = %+v", qe)
	}

	// A deleted project frees its place.
	if _, err := s.SoftDeleteProject(ctx, "b1", "usr_2", "test", true, event(models.AuditProjectDelete, "project", "b1")); err != nil {
		t.Fatal(err)
	}
	if err := createOwned(s, "b2", "org_pay", "usr_2"); err != nil {
		t.Fatalf("after deleting one: %v", err)
	}

	// Lowering below usage keeps existing projects and blocks new ones.
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) { q.Limits.OrgProjects = intp(1) })
	if ps, _ := s.ListProjects(ctx); len(ps) != 4 {
		t.Fatalf("projects after lowering the limit = %d, want 4 kept", len(ps))
	}
	wantQuota(t, createOwned(s, "c1", "org_pay", ""), models.QuotaOrgProjects, "over the lowered limit")

	// Unlimited organization; a member limit replaces the per-user limit.
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) { q.Limits.OrgProjects = intp(models.Unlimited) })
	if err := s.SetMemberQuota(ctx, "org_pay", "usr_1", intp(3), event(models.AuditQuotaMember, "user", "usr_1")); err != nil {
		t.Fatal(err)
	}
	if err := createOwned(s, "a3", "org_pay", "usr_1"); err != nil {
		t.Fatalf("with a member limit of 3: %v", err)
	}
	wantQuota(t, createOwned(s, "a4", "org_pay", "usr_1"), models.QuotaUserProjects, "member at their own limit")

	u, err := s.GetQuotaUsage(ctx, "org_pay")
	if err != nil || u.Projects != 4 || u.OwnedByUser["usr_1"] != 3 || u.OwnedByUser["usr_2"] != 1 {
		t.Fatalf("usage = %+v, %v", u, err)
	}

	// Transfers check the recipient's limit in the project's organization.
	wantQuota(t, s.TransferProject(ctx, "b2", "usr_1", event(models.AuditProjectTransfer, "project", "b2")), models.QuotaUserProjects, "transfer to an owner at their limit")
	if p, _ := s.GetProjectByID(ctx, "b2"); p.OwnerID != "usr_2" {
		t.Fatal("a refused transfer must not change the owner")
	}
	if err := s.TransferProject(ctx, "a3", "usr_2", event(models.AuditProjectTransfer, "project", "a3")); err != nil {
		t.Fatalf("transfer to an owner under their limit: %v", err)
	}

	// Pages have their own limit, and don't use up projects.
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) { q.Limits.OrgProjects, q.Limits.UserPages = intp(4), intp(2) })
	page := func(id, owner string) error {
		return s.CreateProject(ctx, &models.Project{ID: id, Slug: id, Name: id, OrgID: "org_pay", OwnerID: owner, Kind: models.KindPage})
	}
	for _, id := range []string{"p1", "p2"} {
		if err := page(id, "usr_1"); err != nil {
			t.Fatalf("page %s with the organization's projects full: %v", id, err)
		}
	}
	wantQuota(t, page("p3", "usr_1"), models.QuotaUserPages, "third page")
	if err := page("p3", "usr_2"); err != nil {
		t.Fatal(err)
	}
	wantQuota(t, s.TransferProject(ctx, "p3", "usr_1", event(models.AuditProjectTransfer, "project", "p3")), models.QuotaUserPages, "transfer of a page")
	if p, err := s.GetProjectBySlug(ctx, "p1"); err != nil || !p.IsPage() {
		t.Fatalf("page = %+v, %v", p, err)
	}
	if p, err := s.GetProjectByID(ctx, "a1"); err != nil || p.Kind != models.KindApp {
		t.Fatalf("project = %+v, %v", p, err)
	}
	if u, _ := s.GetQuotaUsage(ctx, "org_pay"); u.Projects != 4 {
		t.Fatalf("usage counts pages as projects: %+v", u)
	}
}

func testConcurrentProjectQuota(t *testing.T, s store.Store) {
	mustCreateOrg(t, s, "org_pay", "payments")
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) { q.Limits.OrgProjects = intp(5) })
	var created, refused atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := createOwned(s, fmt.Sprintf("p%02d", i), "org_pay", "")
			var qe *models.QuotaError
			switch {
			case err == nil:
				created.Add(1)
			case errors.As(err, &qe):
				refused.Add(1)
			default:
				t.Errorf("create p%02d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	if created.Load() != 5 || refused.Load() != 15 {
		t.Fatalf("created %d, refused %d; want exactly 5 under a limit of 5", created.Load(), refused.Load())
	}
}

// queueTo creates a QUEUED deployment for a target and branch.
func queueTo(t *testing.T, s store.Store, projectID, id, target, branch string, at time.Time) {
	t.Helper()
	d := &models.Deployment{ID: id, ProjectID: projectID, Trigger: models.TriggerManual, Status: models.StatusQueued,
		Target: target, Branch: branch, CreatedAt: at}
	if err := s.CreateDeployment(ctx, d); err != nil {
		t.Fatal(err)
	}
}

func testClaimLanesAndBuildLimits(t *testing.T, s store.Store) {
	mustCreateOrg(t, s, "org_pay", "payments")
	mustCreateOrg(t, s, "org_ops", "operations")
	if err := createOwned(s, "web", "org_pay", ""); err != nil {
		t.Fatal(err)
	}
	if err := createOwned(s, "api", "org_pay", ""); err != nil {
		t.Fatal(err)
	}
	if err := createOwned(s, "ops", "org_ops", ""); err != nil {
		t.Fatal(err)
	}

	// Production and previews are separate lanes, up to 2 builds per project.
	queueTo(t, s, "web", "live1", "", "main", base)
	queueTo(t, s, "web", "live2", models.TargetNext, "main", base.Add(time.Minute))
	queueTo(t, s, "web", "pa", models.TargetPreview, "feature-a", base.Add(2*time.Minute))
	queueTo(t, s, "web", "pb", models.TargetPreview, "feature-b", base.Add(3*time.Minute))
	if d := claim(t, s); d.ID != "live1" {
		t.Fatalf("first claim = %s, want live1", d.ID)
	}
	if d := claim(t, s); d.ID != "pa" {
		t.Fatalf("second claim = %s, want pa (the production lane is busy)", d.ID)
	}
	_, err := s.ClaimNextDeployment(ctx)
	wantErr(t, err, store.ErrNotFound, "project at its build limit")
	if d := status(t, s, "pb"); d.Status != models.StatusQueued {
		t.Fatalf("pb = %s, want QUEUED while waiting for capacity", d.Status)
	}

	// The organization limit counts every project in it, and a full
	// organization does not block another one.
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) { q.Limits.OrgBuilds = intp(2) })
	queueTo(t, s, "api", "api1", "", "main", base.Add(4*time.Minute))
	queueTo(t, s, "ops", "ops1", "", "main", base.Add(5*time.Minute))
	if d := claim(t, s); d.ID != "ops1" {
		t.Fatalf("claim = %s, want ops1 from the other organization", d.ID)
	}
	_, err = s.ClaimNextDeployment(ctx)
	wantErr(t, err, store.ErrNotFound, "organization at its build limit")

	// Finishing a build frees capacity; the oldest eligible work runs next.
	finish(t, s, "pa")
	if d := claim(t, s); d.ID != "pb" {
		t.Fatalf("after pa finished: claim = %s, want pb", d.ID)
	}
	// Lowering the limit below usage keeps running builds.
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) { q.Limits.OrgBuilds = intp(1) })
	if d := status(t, s, "live1"); d.Status != models.StatusBuilding {
		t.Fatalf("live1 = %s after lowering the limit, want BUILDING", d.Status)
	}
	finish(t, s, "live1")
	_, err = s.ClaimNextDeployment(ctx)
	wantErr(t, err, store.ErrNotFound, "still at the lowered limit")
	finish(t, s, "pb")
	if d := claim(t, s); d.ID != "live2" {
		t.Fatalf("claim = %s, want live2 (oldest waiting in org_pay)", d.ID)
	}
	u, err := s.GetQuotaUsage(ctx, "org_pay")
	if err != nil || u.ActiveBuilds != 1 || u.BuildsByProject["web"] != 1 {
		t.Fatalf("usage = %+v, %v", u, err)
	}
}

func testReleaseLease(t *testing.T, s store.Store) {
	if err := createOwned(s, "web", "", ""); err != nil {
		t.Fatal(err)
	}
	queueTo(t, s, "web", "live1", "", "main", base)
	queueTo(t, s, "web", "pa", models.TargetPreview, "feature-a", base.Add(time.Minute))
	claim(t, s)
	claim(t, s)
	_, err := s.AcquireRelease(ctx, "live1")
	wantErr(t, err, store.ErrNotFound, "lease before DEPLOYING")
	startDeploy(t, s, "live1")
	startDeploy(t, s, "pa")
	if ok, err := s.AcquireRelease(ctx, "live1"); !ok || err != nil {
		t.Fatalf("first release lease = %v, %v", ok, err)
	}
	if ok, err := s.AcquireRelease(ctx, "live1"); !ok || err != nil {
		t.Fatalf("re-acquiring a held lease = %v, %v", ok, err)
	}
	if ok, err := s.AcquireRelease(ctx, "pa"); ok || err != nil {
		t.Fatalf("second release while one runs = %v, %v; want to wait", ok, err)
	}
	if err := s.FinishDeploy(ctx, "live1", models.DeployOutcome{Status: models.StatusReady}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.AcquireRelease(ctx, "pa"); !ok || err != nil {
		t.Fatalf("after the first release finished = %v, %v", ok, err)
	}
}

func testConcurrentClaimsUnderOrgLimit(t *testing.T, s store.Store) {
	mustCreateOrg(t, s, "org_pay", "payments")
	setOrgQuota(t, s, "org_pay", func(q *models.OrgQuota) { q.Limits.OrgBuilds = intp(2) })
	for i := range 6 {
		id := fmt.Sprintf("p%d", i)
		if err := createOwned(s, id, "org_pay", ""); err != nil {
			t.Fatal(err)
		}
		queueTo(t, s, id, "d"+id, "", "main", base.Add(time.Duration(i)*time.Minute))
	}
	var claimed atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.ClaimNextDeployment(ctx)
			switch {
			case err == nil:
				claimed.Add(1)
			case !errors.Is(err, store.ErrNotFound):
				t.Errorf("claim: %v", err)
			}
		}()
	}
	wg.Wait()
	if claimed.Load() != 2 {
		t.Fatalf("concurrent claims started %d builds under an organization limit of 2", claimed.Load())
	}
}
