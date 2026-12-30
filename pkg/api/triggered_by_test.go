package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/app2it/app2it/pkg/models"
)

func TestDeploymentsSayWhoStartedThem(t *testing.T) {
	f := newFixture(t, &fakeResolver{})
	ctx := context.Background()
	user, err := f.st.GetUserByEmail(ctx, "other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.st.GetProjectBySlug(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	p.ManualDeploy = false
	want := map[string][2]string{} // deployment ID: who, and the address shown
	for pusher, who := range map[string][2]string{
		user.Email:            {user.ID, user.Email},
		"github:octocat":      {"github:octocat", ""},
		"unknown@example.com": {"", ""},
	} {
		_, res := handlePush(ctx, f.st, options{}, p, models.PushEvent{ProjectSlug: "demo", CommitSHA: testSHA, Branch: "main", PushedBy: pusher})
		if res.DeploymentID == "" {
			t.Fatalf("push by %s: %+v", pusher, res)
		}
		want[res.DeploymentID] = who
	}
	list := decode[[]models.Deployment](t, do(withToken(f.h, f.owner), http.MethodGet, "/api/projects/demo/deployments", ""), http.StatusOK)
	if len(list) != len(want) {
		t.Fatalf("%d deployments, want %d", len(list), len(want))
	}
	for _, d := range list {
		if got := [2]string{d.TriggeredBy, d.TriggeredByEmail}; got != want[d.ID] {
			t.Errorf("%s started by %q, want %q", d.ID, got, want[d.ID])
		}
	}
}
