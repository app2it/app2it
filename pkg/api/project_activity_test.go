package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

func TestProjectActivity(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	owner := withToken(f.h, f.owner)

	rec := do(owner, http.MethodGet, "/api/projects/demo/activity", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "[]\n" {
		t.Fatalf("empty activity: %d %s", rec.Code, rec.Body)
	}
	for i, ev := range []*models.AuditEvent{
		{Action: models.AuditDeployRequest, Detail: map[string]string{"slug": "demo", "commit": testSHA, "deployment": "dep_1"}},
		{Action: models.AuditDatabaseCredentials, Detail: map[string]string{"slug": "demo", "database": "demo_db"}},
		{Action: models.AuditPreviewLink, Detail: map[string]string{"slug": "demo", "host": "secret-host", "expires": "soon"}},
	} {
		ev.ID = "aud_act_" + string(rune('a'+i))
		ev.ActorID, ev.Source, ev.TargetType, ev.TargetID = f.userID("owner@example.com"), "192.0.2.9", "project", "prj_1"
		if err := f.st.AppendAuditEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.st.AppendAuditEvent(ctx, &models.AuditEvent{ID: "aud_user", Action: models.AuditUserCreate, TargetType: "user", TargetID: "prj_1"}); err != nil {
		t.Fatal(err)
	}

	rec = do(owner, http.MethodGet, "/api/projects/demo/activity", "")
	var got []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil || len(got) != 3 {
		t.Fatalf("activity: %d %s", rec.Code, rec.Body)
	}
	if got[0]["action"] != models.AuditPreviewLink || got[0]["detail"] != nil || got[2]["action"] != models.AuditDeployRequest {
		t.Fatalf("newest first, preview host withheld: %s", rec.Body)
	}
	if d := got[2]["detail"].(map[string]any); d["commit"] != testSHA || d["deployment"] != "dep_1" || d["slug"] != nil {
		t.Fatalf("deploy detail: %v", d)
	}
	for _, item := range got {
		if item["actor"] != "owner@example.com" {
			t.Fatalf("activity doesn't name the owner: %v", item)
		}
		if item["source"] != nil || item["actor_id"] != nil || item["hash"] != nil {
			t.Fatalf("activity exposes audit internals: %v", item)
		}
	}
	if rec := do(withToken(f.h, f.other), http.MethodGet, "/api/projects/demo/activity", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("non-member: %d", rec.Code)
	}
}
