package storetest

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

// event returns an unsealed audit event by usr_admin.
func event(action, targetType, targetID string) *models.AuditEvent {
	return &models.AuditEvent{ID: fmt.Sprintf("aud_%s_%s_%d", action, targetID, time.Now().UnixNano()),
		ActorID: "usr_admin", Source: "192.0.2.1",
		Action: action, TargetType: targetType, TargetID: targetID}
}

// auditLog returns the whole log after checking its hash chain.
func auditLog(t *testing.T, s store.Store) []*models.AuditEvent {
	t.Helper()
	events, err := s.ListAuditEvents(ctx, 0, 1000)
	if err != nil {
		t.Fatalf("list audit events: %v", err)
	}
	if _, err := models.VerifyAuditChain(events, 0, ""); err != nil {
		t.Fatalf("audit chain: %v", err)
	}
	return events
}

func wantAudit(t *testing.T, s store.Store, actions ...string) {
	t.Helper()
	events := auditLog(t, s)
	if len(events) != len(actions) {
		t.Fatalf("audit log has %d events, want %v", len(events), actions)
	}
	for i, e := range events {
		if e.Action != actions[i] {
			t.Fatalf("audit event %d = %s, want %s", i+1, e.Action, actions[i])
		}
	}
}

func testUserLifecycle(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	if err := s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_1", UserID: "usr_1", TokenHash: "h1"}); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListUsers(ctx, false)
	if err != nil || len(list) != 2 || list[0].ID != "usr_admin" || list[1].ID != "usr_1" {
		t.Fatalf("list users oldest first: %+v, %v", list, err)
	}

	// Disable and enable, each with its audit event.
	if err := s.SetUserDisabled(ctx, "usr_1", true, event(models.AuditUserDisable, "user", "usr_1")); err != nil {
		t.Fatalf("disable: %v", err)
	}
	u, _ := s.GetUserByID(ctx, "usr_1")
	if u.DisabledAt == nil || u.Active() || u.Status() != "disabled" {
		t.Fatalf("disabled user = %+v", u)
	}
	if err := s.SetUserDisabled(ctx, "usr_1", false, event(models.AuditUserEnable, "user", "usr_1")); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if u, _ := s.GetUserByID(ctx, "usr_1"); !u.Active() {
		t.Fatalf("enabled user = %+v", u)
	}
	// A failed change writes no audit event.
	wantErr(t, s.SetUserDisabled(ctx, "ghost", true, event(models.AuditUserDisable, "user", "ghost")), store.ErrNotFound, "disable unknown")
	wantAudit(t, s, models.AuditUserDisable, models.AuditUserEnable)

	// Soft delete keeps the record, removes access and hides it from lists.
	if err := s.SoftDeleteUser(ctx, "usr_1", "left the company", event(models.AuditUserDelete, "user", "usr_1")); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	u, err = s.GetUserByID(ctx, "usr_1")
	if err != nil || u.DeletedAt == nil || u.DeletedBy != "usr_admin" || u.DeleteReason != "left the company" || u.Status() != "deleted" {
		t.Fatalf("deleted user = %+v, %v", u, err)
	}
	if _, err := s.GetUserByEmail(ctx, "ada@example.com"); err != nil {
		t.Errorf("deleted user's email no longer reserved: %v", err)
	}
	if tokens, _ := s.ListAPITokensByUser(ctx, "usr_1"); len(tokens) != 0 {
		t.Errorf("deleted user kept tokens: %+v", tokens)
	}
	if list, _ := s.ListUsers(ctx, false); len(list) != 1 {
		t.Errorf("default list shows deleted users: %+v", list)
	}
	if list, _ := s.ListUsers(ctx, true); len(list) != 2 || list[1].DeletedAt == nil {
		t.Errorf("full list: %+v", list)
	}
	if n, _ := s.CountUsers(ctx); n != 2 {
		t.Errorf("CountUsers = %d; deleted users still count (no new bootstrap admin)", n)
	}
	wantErr(t, s.SoftDeleteUser(ctx, "usr_1", "again", event(models.AuditUserDelete, "user", "usr_1")), store.ErrNotFound, "delete twice")
	wantErr(t, s.SetUserDisabled(ctx, "usr_1", false, event(models.AuditUserEnable, "user", "usr_1")), store.ErrNotFound, "enable deleted")
	wantErr(t, s.SoftDeleteUser(ctx, "ghost", "x", event(models.AuditUserDelete, "user", "ghost")), store.ErrNotFound, "delete unknown")
	wantErr(t, s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_2", UserID: "usr_1", TokenHash: "h2"}), store.ErrNotFound, "token for deleted user")
	wantAudit(t, s, models.AuditUserDisable, models.AuditUserEnable, models.AuditUserDelete)
}

func testReplaceUserTokens(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	for i, owner := range []string{"usr_1", "usr_1", "usr_2"} {
		if err := s.CreateAPIToken(ctx, &models.APIToken{ID: fmt.Sprint("tok_", i), UserID: owner, TokenHash: fmt.Sprint("h", i)}); err != nil {
			t.Fatal(err)
		}
	}
	replacement := &models.APIToken{ID: "tok_new", UserID: "usr_1", Name: "replacement", TokenHash: "hnew", CreatedAt: base}
	n, err := s.ReplaceUserTokens(ctx, "usr_1", replacement, event(models.AuditUserTokensReset, "user", "usr_1"))
	if err != nil || n != 2 {
		t.Fatalf("replace: revoked %d, %v", n, err)
	}
	if list, _ := s.ListAPITokensByUser(ctx, "usr_1"); len(list) != 1 || list[0].ID != "tok_new" {
		t.Fatalf("tokens after replace: %+v", list)
	}
	if events := auditLog(t, s); events[0].Detail["revoked"] != "2" {
		t.Errorf("audit event does not record the revoked count: %+v", events[0].Detail)
	}
	if list, _ := s.ListAPITokensByUser(ctx, "usr_2"); len(list) != 1 {
		t.Fatalf("another user's tokens changed: %+v", list)
	}
	// Revoke only.
	if n, err := s.ReplaceUserTokens(ctx, "usr_1", nil, event(models.AuditUserTokensReset, "user", "usr_1")); err != nil || n != 1 {
		t.Fatalf("revoke all: %d, %v", n, err)
	}
	if list, _ := s.ListAPITokensByUser(ctx, "usr_1"); len(list) != 0 {
		t.Fatalf("tokens after revoke: %+v", list)
	}
	// A clash rolls everything back, audit event included.
	if err := s.CreateAPIToken(ctx, &models.APIToken{ID: "tok_keep", UserID: "usr_1", TokenHash: "hkeep"}); err != nil {
		t.Fatal(err)
	}
	_, err = s.ReplaceUserTokens(ctx, "usr_1", &models.APIToken{ID: "tok_x", UserID: "usr_1", TokenHash: "h2"}, event(models.AuditUserTokensReset, "user", "usr_1"))
	wantErr(t, err, store.ErrAlreadyExists, "replacement hash clash")
	if list, _ := s.ListAPITokensByUser(ctx, "usr_1"); len(list) != 1 || list[0].ID != "tok_keep" {
		t.Fatalf("failed replace changed tokens: %+v", list)
	}
	_, err = s.ReplaceUserTokens(ctx, "ghost", nil, event(models.AuditUserTokensReset, "user", "ghost"))
	wantErr(t, err, store.ErrNotFound, "unknown user")
	wantAudit(t, s, models.AuditUserTokensReset, models.AuditUserTokensReset)
}

func testTransferProject(t *testing.T, s store.Store) {
	mustCreateUser(t, s, "usr_admin", "admin@example.com")
	mustCreateUser(t, s, "usr_1", "ada@example.com")
	mustCreateUser(t, s, "usr_2", "bob@example.com")
	if err := s.CreateProject(ctx, &models.Project{ID: "proj_a", Slug: "a", OwnerID: "usr_1", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	if err := s.TransferProject(ctx, "proj_a", "usr_2", event(models.AuditProjectTransfer, "project", "proj_a")); err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if p, _ := s.GetProjectByID(ctx, "proj_a"); p.OwnerID != "usr_2" {
		t.Fatalf("owner = %q", p.OwnerID)
	}
	if err := s.SoftDeleteUser(ctx, "usr_1", "left", event(models.AuditUserDelete, "user", "usr_1")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.TransferProject(ctx, "proj_a", "usr_1", event(models.AuditProjectTransfer, "project", "proj_a")), store.ErrNotFound, "transfer to deleted user")
	wantErr(t, s.TransferProject(ctx, "proj_a", "ghost", event(models.AuditProjectTransfer, "project", "proj_a")), store.ErrNotFound, "transfer to unknown user")
	wantErr(t, s.TransferProject(ctx, "proj_x", "usr_2", event(models.AuditProjectTransfer, "project", "proj_x")), store.ErrNotFound, "unknown project")
	if p, _ := s.GetProjectByID(ctx, "proj_a"); p.OwnerID != "usr_2" {
		t.Fatalf("failed transfer changed owner to %q", p.OwnerID)
	}
	wantAudit(t, s, models.AuditProjectTransfer, models.AuditUserDelete)
}

func testAuditLog(t *testing.T, s store.Store) {
	if events, err := s.ListAuditEvents(ctx, 0, 10); err != nil || len(events) != 0 {
		t.Fatalf("empty log: %+v, %v", events, err)
	}
	first := event(models.AuditUserCreate, "user", "usr_1")
	first.Detail = map[string]string{"user": "usr_1", "admin": "false"}
	if err := s.AppendAuditEvent(ctx, first); err != nil {
		t.Fatalf("append: %v", err)
	}
	if first.Seq != 1 || first.Hash == "" || first.PrevHash != "" || first.Time.IsZero() {
		t.Fatalf("append did not seal the event: %+v", first)
	}
	wantErr(t, s.AppendAuditEvent(ctx, &models.AuditEvent{ID: first.ID, Action: models.AuditUserCreate}), store.ErrAlreadyExists, "duplicate id")

	// Concurrent appends still form one gapless chain.
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- s.AppendAuditEvent(ctx, event(models.AuditUserCreate, "user", fmt.Sprint("usr_c", i)))
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent append: %v", err)
		}
	}
	events := auditLog(t, s)
	if len(events) != 21 || events[0].Detail["user"] != "usr_1" || events[0].Hash != first.Hash {
		t.Fatalf("log = %d events, first %+v", len(events), events[0])
	}

	// Pages continue after a sequence number and verify on their own.
	all, err := s.ListAuditEvents(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if latest, err := s.LatestAuditEvents(ctx, 2); err != nil || len(latest) != 2 || latest[0].Seq != all[len(all)-2].Seq || latest[1].Seq != all[len(all)-1].Seq {
		t.Fatalf("latest events = %+v, %v", latest, err)
	}
	if latest, err := s.LatestAuditEvents(ctx, 1000); err != nil || len(latest) != len(all) || latest[0].Seq != all[0].Seq {
		t.Fatalf("all as latest = %d of %d, %v", len(latest), len(all), err)
	}
	page, err := s.ListAuditEvents(ctx, 5, 10)
	if err != nil || len(page) != 10 || page[0].Seq != 6 || page[9].Seq != 15 {
		t.Fatalf("page after 5: %d events, %v", len(page), err)
	}
	if _, err := models.VerifyAuditChain(page, 5, events[4].Hash); err != nil {
		t.Errorf("page chain: %v", err)
	}

	// A target's events come newest first, limited, without other targets.
	for _, action := range []string{models.AuditDeployRequest, models.AuditEnvSet, models.AuditDeployPromote} {
		if err := s.AppendAuditEvent(ctx, event(action, "project", "prj_1")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AppendAuditEvent(ctx, event(models.AuditDeployRequest, "project", "prj_2")); err != nil {
		t.Fatal(err)
	}
	latest, err := s.ListTargetAuditEvents(ctx, "project", "prj_1", 2)
	if err != nil || len(latest) != 2 || latest[0].Action != models.AuditDeployPromote || latest[1].Action != models.AuditEnvSet || latest[0].Seq <= latest[1].Seq {
		t.Fatalf("latest project events: %+v, %v", latest, err)
	}
	if none, err := s.ListTargetAuditEvents(ctx, "user", "prj_1", 10); err != nil || len(none) != 0 {
		t.Fatalf("other target type: %+v, %v", none, err)
	}
}
