package router

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/appauth"
	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
)

const testOrigin = "id.shard.lambda-web.us-east-1.on.aws"

// protectedFixture is a router over a store with project prj_1 ("shop")
// and one preview, and the preview's label.
func protectedFixture(t *testing.T) (*Router, *fakeKeys, *store.MemStore, *models.Project, string) {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemStore()
	p := &models.Project{ID: "prj_1", Slug: "shop"}
	if err := st.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	pv, err := st.TouchPreview(ctx, "prj_1", "shop", "feature/x", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r, keys, _ := fixture()
	r.Protections = st
	return r, keys, st, p, pv.Label
}

func TestPublishFollowsProtection(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, preview := protectedFixture(t)
	publish := func(label string, private bool) {
		t.Helper()
		if _, err := r.Publish(ctx, label, "arn:fn", "fn", "production", testOrigin, deployer.RouteAccess{ProjectID: "prj_1", Private: private}); err != nil {
			t.Fatal(err)
		}
	}
	publish("shop", false)
	publish(preview, true)
	if keys.values["shop"] != testOrigin || keys.values[preview] != "p:"+testOrigin {
		t.Fatalf("unprotected values = %v", keys.values)
	}
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	publish("shop", false)
	publish("shop--next", true)
	for _, label := range []string{"shop", "shop--next"} {
		if keys.values[label] != "a:prj_1:"+testOrigin {
			t.Fatalf("%s = %q while protected", label, keys.values[label])
		}
	}

	cookie, err := r.ProbeCookie(ctx, "shop", deployer.RouteAccess{ProjectID: "prj_1"})
	if err != nil || !strings.HasPrefix(cookie, appauth.ProbeCookieName+"=") {
		t.Fatalf("protected probe cookie = %q, %v", cookie, err)
	}
	seal, err := r.AppAuthSealKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(cookie, appauth.ProbeCookieName+"=")
	exp, _, _ := strings.Cut(token, ".")
	sec, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Until(time.Unix(sec, 0)) > appauth.ProbeTokenTTL {
		t.Fatalf("probe expiry %q", exp)
	}
	if want := appauth.ProbeToken(seal, "shop.example.test", time.Unix(sec, 0)); token != want {
		t.Fatalf("probe token = %q, want %q", token, want)
	}
	if err := st.SetAppProtection(ctx, "prj_1", false, nil); err != nil {
		t.Fatal(err)
	}
	if cookie, err := r.ProbeCookie(ctx, "shop", deployer.RouteAccess{ProjectID: "prj_1"}); err != nil || cookie != "" {
		t.Fatalf("public probe cookie = %q, %v", cookie, err)
	}
	if cookie, err := r.ProbeCookie(ctx, "shop--next", deployer.RouteAccess{ProjectID: "prj_1", Private: true}); err != nil || !strings.HasPrefix(cookie, PreviewCookie+"=") {
		t.Fatalf("private probe cookie = %q, %v", cookie, err)
	}
}

func TestPublishRefusesUnroutableProjectIDs(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj:bad", Slug: "bad"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppProtection(ctx, "prj:bad", true, nil); err != nil {
		t.Fatal(err)
	}
	r, keys, _ := fixture()
	r.Protections = st
	if _, err := r.Publish(ctx, "bad", "arn:fn", "fn", "production", testOrigin, deployer.RouteAccess{ProjectID: "prj:bad"}); err == nil || keys.values["bad"] != "" {
		t.Fatalf("published %q, err %v", keys.values["bad"], err)
	}
}

func TestApplyProtectionRewritesEveryHost(t *testing.T) {
	ctx := context.Background()
	r, keys, st, p, preview := protectedFixture(t)
	for label, private := range map[string]bool{"shop": false, "shop--next": true, preview: true} {
		if _, err := r.Publish(ctx, label, "arn:fn", "fn", "production", testOrigin, deployer.RouteAccess{ProjectID: "prj_1", Private: private}); err != nil {
			t.Fatal(err)
		}
	}
	keys.values["shopping"] = testOrigin // another project's host is never touched
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.ApplyProtection(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"shop", "shop--next", preview} {
		if keys.values[label] != "a:prj_1:"+testOrigin {
			t.Fatalf("%s = %q after protecting", label, keys.values[label])
		}
	}
	if err := st.SetAppProtection(ctx, "prj_1", false, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.ApplyProtection(ctx, p); err != nil {
		t.Fatal(err)
	}
	if keys.values["shop"] != testOrigin || keys.values["shop--next"] != "p:"+testOrigin || keys.values[preview] != "p:"+testOrigin {
		t.Fatalf("after unprotecting: %v", keys.values)
	}
	if keys.values["shopping"] != testOrigin {
		t.Fatal("another project's route changed")
	}
	// Hosts that were never published stay absent.
	delete(keys.values, "shop--next")
	if err := r.ApplyProtection(ctx, p); err != nil || keys.values["shop--next"] != "" {
		t.Fatalf("absent host written: %q, %v", keys.values["shop--next"], err)
	}
}

func TestBackfillPublishesProtectedLiveHost(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_existing", Slug: "existing"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppProtection(ctx, "prj_existing", true, nil); err != nil {
		t.Fatal(err)
	}
	r, keys, _ := fixture()
	r.Protections = st
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(keys.values["existing"], "a:prj_existing:") {
		t.Fatalf("live value = %q", keys.values["existing"])
	}
}

func TestRouteStateTracksProtection(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_1", Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	before, err := routeState(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	after, err := routeState(ctx, st)
	if err != nil || before["prj_1"] == after["prj_1"] {
		t.Fatalf("state did not change: %v -> %v (%v)", before, after, err)
	}
}

func TestApplyProtectionRefusesCorruptValues(t *testing.T) {
	ctx := context.Background()
	r, keys, st, p, _ := protectedFixture(t)
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"p:", "a:prj_1:", "garbage"} {
		keys.values["shop"] = value
		if err := r.ApplyProtection(ctx, p); err == nil || keys.values["shop"] != value {
			t.Fatalf("%q became %q, err %v", value, keys.values["shop"], err)
		}
	}
}

func TestPruneRemovesOrphanedProtectedRoutes(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, preview := protectedFixture(t)
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	value := "a:prj_1:" + testOrigin
	for _, label := range []string{"shop", "shop--next", preview, "oldshop"} {
		keys.values[label] = value
	}
	keys.values["gone"] = "a:prj_missing:" + testOrigin // a project that no longer exists
	keys.values["corrupt"] = "a:prj_1:"                 // not a route; left alone
	keys.values["shopp"] = "p:" + testOrigin            // private values stay untouched
	if err := r.prune(ctx, st, maps.Clone(keys.values), nil); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"oldshop", "gone"} {
		if _, ok := keys.values[label]; ok {
			t.Fatalf("orphaned %s survived: %v", label, keys.values)
		}
	}
	for _, label := range []string{"shop", "shop--next", preview, "corrupt", "shopp"} {
		if _, ok := keys.values[label]; !ok {
			t.Fatalf("%s removed: %v", label, keys.values)
		}
	}
}

func (r *Router) isPending(id string) bool {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.pending[id]
}

// A failed update is retried on the next reconciliation even when the
// protection setting looks unchanged: off then on again within one tick.
func TestReconcileRetriesFailedProtection(t *testing.T) {
	ctx := context.Background()
	r, keys, st, p, _ := protectedFixture(t)
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	previous := r.reconcile(ctx, st, nil, false)
	if keys.values["shop"] != "a:prj_1:"+testOrigin {
		t.Fatalf("live value = %q", keys.values["shop"])
	}
	if err := st.SetAppProtection(ctx, "prj_1", false, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.ApplyProtection(ctx, p); err != nil || keys.values["shop"] != testOrigin {
		t.Fatalf("unprotected value = %q, %v", keys.values["shop"], err)
	}
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	keys.putErrors = 1
	if err := r.ApplyProtection(ctx, p); err == nil || !r.isPending("prj_1") {
		t.Fatalf("failure not recorded: %v", err)
	}
	r.reconcile(ctx, st, previous, false)
	if keys.values["shop"] != "a:prj_1:"+testOrigin || r.isPending("prj_1") {
		t.Fatalf("not healed: %q, pending %v", keys.values["shop"], r.isPending("prj_1"))
	}
}

// A pending project that has been deleted is dropped.
func TestReconcileDropsDeletedPendingProject(t *testing.T) {
	ctx := context.Background()
	r, _, st, _, _ := protectedFixture(t)
	r.setPending("prj_gone", true)
	r.reconcile(ctx, st, nil, false)
	if r.isPending("prj_gone") {
		t.Fatal("deleted project still pending")
	}
}

// The periodic sweep rewrites drifted hosts of protected projects.
func TestReconcileSweepRewritesDrift(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, _ := protectedFixture(t)
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	previous := r.reconcile(ctx, st, nil, false)
	keys.values["shop"] = testOrigin // drift
	previous = r.reconcile(ctx, st, previous, false)
	if keys.values["shop"] != testOrigin {
		t.Fatalf("unchanged state rewrote routes: %q", keys.values["shop"])
	}
	r.reconcile(ctx, st, previous, true)
	if keys.values["shop"] != "a:prj_1:"+testOrigin {
		t.Fatalf("drift survived the sweep: %q", keys.values["shop"])
	}
}

// A sweep that finds nothing drifted makes one billed call, the listing,
// however many hosts the protected projects have; a drifted host is still
// rewritten, and a listing spread over pages is read whole.
func TestSweepListsTheStoreOnce(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, _ := protectedFixture(t)
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	previous := r.reconcile(ctx, st, nil, false)
	if keys.values["shop"] != "a:prj_1:"+testOrigin {
		t.Fatalf("live value = %q", keys.values["shop"])
	}
	for _, other := range []string{"aa", "bb", "zz"} { // other apps' routes, so the listing spans pages
		keys.values[other] = testOrigin
	}
	keys.pageSize = 2
	keys.calls = 0
	previous = r.reconcile(ctx, st, previous, true)
	if want := (len(keys.values) + 1) / 2; keys.calls != want || want < 2 {
		t.Fatalf("an unchanged sweep made %d API calls, want %d (one per listing page)", keys.calls, want)
	}
	keys.values[models.NextLabel("shop")] = testOrigin // drift on the second page or later
	keys.calls = 0
	r.reconcile(ctx, st, previous, true)
	if keys.values[models.NextLabel("shop")] != "p:"+testOrigin && keys.values[models.NextLabel("shop")] != "a:prj_1:"+testOrigin {
		t.Fatalf("drift survived the sweep: %q", keys.values[models.NextLabel("shop")])
	}
	if keys.calls <= len(keys.values) {
		t.Fatalf("a drifted host was not rewritten (%d calls)", keys.calls)
	}
}

// Ticks without a sweep make no route store calls once routes are current.
func TestQuietTicksCallNothing(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, _ := protectedFixture(t)
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	previous := r.reconcile(ctx, st, nil, false)
	keys.calls = 0
	for range 5 {
		previous = r.reconcile(ctx, st, previous, false)
	}
	if keys.calls != 0 {
		t.Fatalf("quiet ticks made %d API calls", keys.calls)
	}
}

// One project's failed protection update does not stop the backfill.
func TestBackfillContinuesPastProtectionFailure(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, _ := protectedFixture(t)
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_2", Slug: "other"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppProtection(ctx, "prj_1", true, nil); err != nil {
		t.Fatal(err)
	}
	keys.values["shop--next"] = "garbage" // ApplyProtection refuses it
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	if keys.values["other"] != testOrigin || keys.values["shop"] != "a:prj_1:"+testOrigin {
		t.Fatalf("values = %v", keys.values)
	}
	if !r.isPending("prj_1") || r.isPending("prj_2") {
		t.Fatal("pending set wrong")
	}
}

// flipProtections turns protection on right after the first read, as an
// owner enabling sign-in while a deployment publishes.
type flipProtections struct {
	*store.MemStore
	mu      sync.Mutex
	flipped bool
}

func (f *flipProtections) GetAppAuthPolicy(ctx context.Context, id string) (*models.AppAuthPolicy, error) {
	policy, err := f.MemStore.GetAppAuthPolicy(ctx, id)
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.flipped {
		f.flipped = true
		if err := f.MemStore.SetAppProtection(ctx, id, true, nil); err != nil {
			return nil, err
		}
	}
	return policy, err
}

func TestPublishRechecksProtectionAfterWriting(t *testing.T) {
	ctx := context.Background()
	r, keys, st, _, _ := protectedFixture(t)
	r.Protections = &flipProtections{MemStore: st}
	if _, err := r.Publish(ctx, "shop", "arn:fn", "fn", "production", testOrigin, deployer.RouteAccess{ProjectID: "prj_1"}); err != nil {
		t.Fatal(err)
	}
	if keys.values["shop"] != "a:prj_1:"+testOrigin {
		t.Fatalf("first publish left %q", keys.values["shop"])
	}
}
