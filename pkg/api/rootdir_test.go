package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
)

// fakeTrees hashes apps/web at each commit from a table.
type fakeTrees map[string]string

func (f fakeTrees) TreeHash(_ context.Context, _, sha, dir string) (string, error) {
	return f[sha+":"+dir], nil
}

func TestRootDirSettingsAndUnchangedPushes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, &fakeResolver{})
	h := withToken(f.h, f.owner)

	if rec := do(h, http.MethodPost, "/api/projects", `{"name":"Web","root_dir":"/apps/web/"}`); rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"root_dir":"apps/web"`) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPost, "/api/projects", `{"name":"Bad","root_dir":"../x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("create with escaping root: %d", rec.Code)
	}
	if rec := do(h, http.MethodPatch, "/api/projects/demo", `{"root_dir":"apps/api","manual_deploy":false}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"root_dir":"apps/api"`) {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPatch, "/api/projects/demo", `{"root_dir":"a/../.."}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("update with escaping root: %d", rec.Code)
	}

	shaA, shaB, shaC := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	trees := fakeTrees{shaA + ":apps/api": "t1", shaB + ":apps/api": "t1", shaC + ":apps/api": "t2"}
	internal := NewInternalHandler(f.st, "", WithTrees(trees))
	push := func(branch, sha string) models.PushResult {
		_, res := postDeploy(internal, "", pushJSON("demo", branch, sha))
		return res
	}
	if res := push("main", shaA); res.Status != models.PushQueued {
		t.Fatalf("first push: %+v", res)
	}
	// Only another app changed: nothing under apps/api, so no deploy.
	if res := push("main", shaB); res.Status != models.PushIgnored || !strings.Contains(res.Message, "nothing changed under apps/api/") {
		t.Fatalf("unchanged push: %+v", res)
	}
	if res := push("main", shaC); res.Status != models.PushQueued {
		t.Fatalf("changed push: %+v", res)
	}
	// Branches compare with their own previous preview, which stays alive.
	if res := push("feature", shaA); res.Status != models.PushQueued {
		t.Fatalf("first preview push: %+v", res)
	}
	before, _ := f.st.GetPreview(ctx, "prj_1", "feature")
	time.Sleep(5 * time.Millisecond)
	if res := push("feature", shaB); res.Status != models.PushIgnored {
		t.Fatalf("unchanged preview push: %+v", res)
	}
	if after, _ := f.st.GetPreview(ctx, "prj_1", "feature"); !after.LastPushAt.After(before.LastPushAt) {
		t.Fatal("an unchanged push must still keep the preview from expiring")
	}
	// A failed deployment does not count as having the content.
	deps, _ := f.st.ListDeploymentsByProject(ctx, "prj_1")
	for _, d := range deps {
		if d.Branch == "feature" {
			if err := f.st.UpdateDeploymentStatus(ctx, d.ID, models.StatusFailed, "boom"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if res := push("feature", shaB); res.Status != models.PushQueued {
		t.Fatalf("push after a failed deploy must deploy: %+v", res)
	}
	// Without a root dir every push deploys.
	if rec := do(h, http.MethodPatch, "/api/projects/demo", `{"root_dir":""}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if res := push("main", shaC); res.Status != models.PushQueued {
		t.Fatalf("push without root dir: %+v", res)
	}
}
