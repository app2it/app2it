package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/app2it/app2it/pkg/deployer"
	"github.com/app2it/app2it/pkg/models"
	"github.com/app2it/app2it/pkg/store"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	kvstypes "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore/types"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
)

type fakeKeys struct {
	mu           sync.Mutex
	tag          int
	conflicts    int
	putErrors    int // PutKey calls that fail outright
	beforeDelete func(*fakeKeys)
	values       map[string]string
	calls        int // every API call, as AWS bills them
	pageSize     int // ListKeys page size; 0 lists everything at once
}

func (f *fakeKeys) DescribeKeyValueStore(context.Context, *cloudfrontkeyvaluestore.DescribeKeyValueStoreInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.DescribeKeyValueStoreOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return &cloudfrontkeyvaluestore.DescribeKeyValueStoreOutput{ETag: aws.String(fmt.Sprint(f.tag))}, nil
}
func (f *fakeKeys) PutKey(_ context.Context, in *cloudfrontkeyvaluestore.PutKeyInput, _ ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.PutKeyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.putErrors > 0 {
		f.putErrors--
		return nil, errors.New("route store unavailable")
	}
	if f.conflicts > 0 {
		f.conflicts--
		f.tag++
		return nil, &kvstypes.ConflictException{}
	}
	if aws.ToString(in.IfMatch) != fmt.Sprint(f.tag) {
		return nil, &kvstypes.ConflictException{}
	}
	f.tag++
	f.values[aws.ToString(in.Key)] = aws.ToString(in.Value)
	return &cloudfrontkeyvaluestore.PutKeyOutput{}, nil
}
func (f *fakeKeys) DeleteKey(_ context.Context, in *cloudfrontkeyvaluestore.DeleteKeyInput, _ ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.DeleteKeyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.beforeDelete != nil {
		hook := f.beforeDelete
		f.beforeDelete = nil
		hook(f)
	}
	if aws.ToString(in.IfMatch) != fmt.Sprint(f.tag) {
		return nil, &kvstypes.ConflictException{}
	}
	f.tag++
	delete(f.values, aws.ToString(in.Key))
	return &cloudfrontkeyvaluestore.DeleteKeyOutput{}, nil
}

type fakeFunctions struct {
	mu      sync.Mutex
	auth    types.AuthType
	policy  string
	fail    bool
	missing bool
	domains map[string]string
	gone    map[string]bool // functions that don't exist
}

func (f *fakeFunctions) PutResourcePolicy(_ context.Context, in *lambdaweb.PutResourcePolicyInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.PutResourcePolicyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, errors.New("policy refused")
	}
	f.policy = aws.ToString(in.Policy)
	return &lambdaweb.PutResourcePolicyOutput{}, nil
}
func (f *fakeFunctions) GetWebFunctionEndpoint(_ context.Context, in *lambdaweb.GetWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.GetWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.missing || f.gone[aws.ToString(in.FunctionName)] {
		return nil, &types.ResourceNotFoundException{}
	}
	domain := "id.shard.lambda-web.us-east-1.on.aws"
	if value := f.domains[aws.ToString(in.FunctionName)]; value != "" {
		domain = value
	}
	return &lambdaweb.GetWebFunctionEndpointOutput{FunctionArn: aws.String("arn:fn"), DomainName: aws.String(domain), State: types.EndpointStateActive, AuthType: f.auth, UpdateStatus: types.EndpointUpdateStatusSuccessful}, nil
}
func (f *fakeFunctions) UpdateWebFunctionEndpoint(_ context.Context, in *lambdaweb.UpdateWebFunctionEndpointInput, _ ...func(*lambdaweb.Options)) (*lambdaweb.UpdateWebFunctionEndpointOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = in.AuthType
	return &lambdaweb.UpdateWebFunctionEndpointOutput{}, nil
}
func fixture() (*Router, *fakeKeys, *fakeFunctions) {
	keys := &fakeKeys{values: map[string]string{}}
	functions := &fakeFunctions{auth: types.AuthTypeApplicationManaged}
	return &Router{Keys: keys, Functions: functions, KVSARN: "arn:kvs", DistributionARN: "arn:distribution", Domain: "example.test", PollInterval: time.Millisecond}, keys, functions
}
func TestPublishProtectsOriginAndRetriesConflicts(t *testing.T) {
	r, keys, functions := fixture()
	keys.conflicts = 2
	url, err := r.Publish(context.Background(), "demo", "arn:fn", "app2it-demo", "production", "id.shard.lambda-web.us-east-1.on.aws", deployer.RouteAccess{})
	if err != nil || url != "https://demo.example.test" {
		t.Fatalf("url=%s,err=%v", url, err)
	}
	if functions.auth != types.AuthTypeIamAuth || keys.values["demo"] == "" {
		t.Fatal("route or protection missing")
	}
	var policy struct {
		Statement []struct {
			Resource  string
			Condition map[string]map[string]string
		}
	}
	if err := json.Unmarshal([]byte(functions.policy), &policy); err != nil {
		t.Fatal(err)
	}
	if policy.Statement[0].Resource != "arn:fn/endpoint/*" || policy.Statement[0].Condition["StringEquals"]["aws:SourceArn"] != "arn:distribution" {
		t.Fatalf("policy=%s", functions.policy)
	}
	if err := r.Remove(context.Background(), "demo"); err != nil || len(keys.values) != 0 {
		t.Fatalf("remove=%v", err)
	}
}
func TestPolicyFailureNeverPublishes(t *testing.T) {
	r, keys, functions := fixture()
	functions.fail = true
	if _, err := r.Publish(context.Background(), "demo", "arn:fn", "fn", "production", "id.shard.lambda-web.us-east-1.on.aws", deployer.RouteAccess{}); err == nil || len(keys.values) != 0 {
		t.Fatal("failed protection published a route")
	}
}
func TestPublishRejectsUnsafeRoutes(t *testing.T) {
	r, keys, _ := fixture()
	for _, input := range []struct{ slug, domain string }{{"../bad", "id.shard.lambda-web.us-east-1.on.aws"}, {"demo", "169.254.169.254"}, {"demo", "host.example.org"}, {"demo", "id.lambda-web.us-east-1.on.aws:443"}} {
		if _, err := r.Publish(context.Background(), input.slug, "arn:fn", "fn", "production", input.domain, deployer.RouteAccess{}); err == nil {
			t.Errorf("accepted %+v", input)
		}
	}
	if len(keys.values) != 0 {
		t.Fatal("unsafe mapping written")
	}
}
func TestConcurrentProjects(t *testing.T) {
	r, keys, functions := fixture()
	functions.auth = types.AuthTypeIamAuth
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.Publish(context.Background(), fmt.Sprintf("project-%d", i), "arn:fn", "fn", "production", "id.shard.lambda-web.us-east-1.on.aws", deployer.RouteAccess{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(keys.values) != 4 {
		t.Fatalf("lost routes: %v", keys.values)
	}
}

func TestEdgeRouting(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	source, err := os.ReadFile("edge.js")
	if err != nil {
		t.Fatal(err)
	}
	const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" // gitleaks:allow (test key)
	future := time.Now().Add(time.Hour).Unix()
	tokens := map[string]string{
		"VALID":    signToken(key, "shop--feat", future),
		"OTHER":    signToken(key, "shop--next", future),
		"EXPIRED":  signToken(key, "shop--feat", time.Now().Add(-time.Minute).Unix()),
		"WRONGKEY": signToken(strings.Repeat("f", 64), "shop--feat", future),
	}
	program := `const vm=require('vm');const assert=require('assert');let source='';process.stdin.on('data',chunk=>source+=chunk);process.stdin.on('end',async()=>{
const routes={demo:'id.shard.lambda-web.us-east-1.on.aws','shop--feat':'p:pv.shard.lambda-web.us-east-1.on.aws',bad:'p:evil.example.org',_key:process.env.KEY};
let origin=null;const cf={kvs:()=>({get:async key=>{if(!(key in routes))throw Error('missing');return routes[key]}}),updateRequestOrigin:value=>origin=value};
const sandbox={cf,crypto:require('crypto'),Buffer,Date};vm.createContext(sandbox);vm.runInContext(source.replace("import cf from 'cloudfront';",'').replace("import crypto from 'crypto';",'').replace('__APP2IT_DOMAIN__',JSON.stringify('example.test')),sandbox);
const req=(host,extra)=>Object.assign({uri:'/',querystring:{},cookies:{},headers:{host:{value:host}}},extra||{});
for(const host of ['other.test','evil.demo.example.test','unknown.example.test','demo.example.test:443','_key.example.test','bad.example.test']){const out=await sandbox.handler({request:req(host)});assert.equal(out.statusCode,404,host);assert.equal(origin,null)}
const request=req('DEMO.EXAMPLE.TEST',{headers:{host:{value:'DEMO.EXAMPLE.TEST'},authorization:{value:'Bearer user-token'}}});
let out=await sandbox.handler({request});assert.equal(out,request);assert.equal(origin.domainName,'id.shard.lambda-web.us-east-1.on.aws');assert.equal(origin.hostHeader,undefined);assert.equal(origin.sni,undefined);assert.equal(origin.customOriginConfig,undefined);assert.equal(out.headers['x-forwarded-host'].value,'demo.example.test');assert.equal(out.headers.authorization.value,'Bearer user-token');assert.equal(origin.originAccessControlConfig,undefined);
// Private hosts: no cookie, other host's token, expired, wrong key are refused.
origin=null;
for(const c of [undefined,process.env.OTHER,process.env.EXPIRED,process.env.WRONGKEY,'garbage']){const cookies=c?{'__Host-app2it-preview':{value:c}}:{};out=await sandbox.handler({request:req('shop--feat.example.test',{cookies})});assert.equal(out.statusCode,401);assert.equal(origin,null)}
// A valid cookie reaches the app, without the cookie.
const ok=req('shop--feat.example.test',{cookies:{'__Host-app2it-preview':{value:process.env.VALID},session:{value:'s'}}});
out=await sandbox.handler({request:ok});assert.equal(out,ok);assert.equal(origin.domainName,'pv.shard.lambda-web.us-east-1.on.aws');assert.equal(out.cookies['__Host-app2it-preview'],undefined);assert.equal(out.cookies.session.value,'s');
// The auth link sets the cookie and redirects to a relative path only.
out=await sandbox.handler({request:req('shop--feat.example.test',{uri:'/_app2it/auth',querystring:{t:{value:process.env.VALID},next:{value:'%2Fcart%3Fx%3D1'}}})});
assert.equal(out.statusCode,302);assert.equal(out.headers.location.value,'/cart?x=1');assert.equal(out.cookies['__Host-app2it-preview'].value,process.env.VALID);assert.match(out.cookies['__Host-app2it-preview'].attributes,/Secure; HttpOnly; SameSite=Lax; Path=\/; Max-Age=3[0-9]{3}$/);
for(const next of ['https://evil.test','//evil.test','/\\evil.test','%2F%2Fevil.test']){out=await sandbox.handler({request:req('shop--feat.example.test',{uri:'/_app2it/auth',querystring:{t:{value:process.env.VALID},next:{value:next}}})});assert.equal(out.headers.location.value,'/',next)}
out=await sandbox.handler({request:req('shop--feat.example.test',{uri:'/_app2it/auth',querystring:{t:{value:process.env.OTHER}}})});assert.equal(out.statusCode,401);
console.log('edge cases passed');});`
	cmd := exec.Command("node", "-e", program)
	cmd.Stdin = strings.NewReader(string(source))
	cmd.Env = append(os.Environ(), "KEY="+key)
	for name, token := range tokens {
		cmd.Env = append(cmd.Env, name+"="+token)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("edge test: %v\n%s", err, out)
	}
}

func TestSigningKeyAndLinks(t *testing.T) {
	r, keys, _ := fixture()
	ctx := context.Background()
	link, err := r.SignedURL(ctx, "shop--feat", "/cart?x=1", DefaultLinkTTL)
	if err != nil {
		t.Fatal(err)
	}
	key := keys.values[signingKeyName]
	if len(key) != 64 {
		t.Fatalf("signing key = %q", key)
	}
	prefix := "https://shop--feat.example.test/_app2it/auth?t="
	if !strings.HasPrefix(link, prefix) || !strings.HasSuffix(link, "&next=%2Fcart%3Fx%3D1") {
		t.Fatalf("link = %s", link)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(link, prefix), "&next=%2Fcart%3Fx%3D1")
	exp, _, _ := strings.Cut(token, ".")
	expiry, _ := strconv.ParseInt(exp, 10, 64)
	if token != signToken(key, "shop--feat", expiry) || expiry < time.Now().Add(23*time.Hour).Unix() {
		t.Fatalf("token = %s", token)
	}
	// A second router (another control plane) reuses the stored key.
	other := &Router{Keys: keys, KVSARN: "arn:kvs", Domain: "example.test"}
	if k, err := other.signingKey(ctx); err != nil || k != key {
		t.Fatalf("second router key = %q, %v", k, err)
	}
	if cookie, err := r.ProbeCookie(ctx, "shop--next", deployer.RouteAccess{Private: true}); err != nil || !strings.HasPrefix(cookie, PreviewCookie+"=") {
		t.Fatalf("probe cookie = %q, %v", cookie, err)
	}
	for _, bad := range []struct {
		label string
		ttl   time.Duration
	}{{"_key", time.Hour}, {"shop--feat", 0}, {"shop--feat", MaxLinkTTL + time.Second}} {
		if _, err := r.Token(ctx, bad.label, bad.ttl); err == nil {
			t.Errorf("Token(%q, %s) accepted", bad.label, bad.ttl)
		}
	}
}

func TestPrivateRoutesSurviveReconciliation(t *testing.T) {
	r, keys, _ := fixture()
	ctx := context.Background()
	if _, err := r.Publish(ctx, "shop--feat", "arn:fn", "fn", "pv-1", "pv.shard.lambda-web.us-east-1.on.aws", deployer.RouteAccess{Private: true}); err != nil {
		t.Fatal(err)
	}
	if keys.values["shop--feat"] != "p:pv.shard.lambda-web.us-east-1.on.aws" {
		t.Fatalf("private route value = %q", keys.values["shop--feat"])
	}
	keys.values[signingKeyName] = strings.Repeat("a", 64)
	if err := r.Backfill(ctx, store.NewMemStore()); err != nil {
		t.Fatal(err)
	}
	if keys.values["shop--feat"] == "" || keys.values[signingKeyName] == "" {
		t.Fatalf("reconciliation removed private data: %v", keys.values)
	}
}

func TestBackfillExistingAndUndeployedProjects(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			ctx := context.Background()
			st := store.NewMemStore()
			if err := st.CreateProject(ctx, &models.Project{ID: "prj_existing", Slug: "existing"}); err != nil {
				t.Fatal(err)
			}
			if err := st.CreateDeployment(ctx, &models.Deployment{ID: "dep_old", ProjectID: "prj_existing", Status: models.StatusReady, FunctionARN: "arn:revision", DeployedURL: "https://old.on.aws"}); err != nil {
				t.Fatal(err)
			}
			r, keys, functions := fixture()
			functions.missing = missing
			if err := r.Backfill(ctx, st); err != nil {
				t.Fatal(err)
			}
			if missing {
				if len(keys.values) != 0 || functions.policy != "" {
					t.Fatal("undeployed project was published")
				}
				return
			}
			deployment, err := st.GetDeploymentByID(ctx, "dep_old")
			if err != nil || deployment.DeployedURL != "https://existing.example.test" || deployment.FunctionARN != "arn:revision" {
				t.Fatalf("backfill metadata=%+v err=%v", deployment, err)
			}
			if keys.values["existing"] == "" || functions.auth != types.AuthTypeIamAuth {
				t.Fatal("existing project not protected and routed")
			}
			functions.fail = true
			if err := r.Backfill(ctx, st); err == nil {
				t.Fatal("backfill ignored policy failure")
			}
		})
	}
}

func (f *fakeKeys) GetKey(_ context.Context, in *cloudfrontkeyvaluestore.GetKeyInput, _ ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.GetKeyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	value, ok := f.values[aws.ToString(in.Key)]
	if !ok {
		return nil, &kvstypes.ResourceNotFoundException{}
	}
	return &cloudfrontkeyvaluestore.GetKeyOutput{Value: aws.String(value)}, nil
}
func (f *fakeKeys) ListKeys(_ context.Context, in *cloudfrontkeyvaluestore.ListKeysInput, _ ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.ListKeysOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	keys := make([]string, 0, len(f.values))
	for key := range f.values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	start, _ := strconv.Atoi(aws.ToString(in.NextToken))
	end := len(keys)
	if f.pageSize > 0 && start+f.pageSize < end {
		end = start + f.pageSize
	}
	out := &cloudfrontkeyvaluestore.ListKeysOutput{}
	for _, key := range keys[start:end] {
		out.Items = append(out.Items, kvstypes.ListKeysResponseListItem{Key: aws.String(key), Value: aws.String(f.values[key])})
	}
	if end < len(keys) {
		out.NextToken = aws.String(strconv.Itoa(end))
	}
	return out, nil
}

func TestRenameRemovesOldAliasAndPreservesReclaimedSlug(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	project := &models.Project{ID: "prj_a", Slug: "old"}
	if err := st.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	r, keys, functions := fixture()
	functions.domains = map[string]string{"app2it-prj-a": "a.shard.lambda-web.us-east-1.on.aws", "app2it-prj-b": "b.shard.lambda-web.us-east-1.on.aws"}
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	project.Slug = "renamed"
	if err := st.UpdateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	if keys.values["old"] != "" || keys.values["renamed"] != "a.shard.lambda-web.us-east-1.on.aws" {
		t.Fatal(keys.values)
	}
	if err := st.CreateProject(ctx, &models.Project{ID: "prj_b", Slug: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Backfill(ctx, st); err != nil {
		t.Fatal(err)
	}
	if keys.values["old"] != "b.shard.lambda-web.us-east-1.on.aws" || keys.values["renamed"] != "a.shard.lambda-web.us-east-1.on.aws" {
		t.Fatal("reclaimed slug disturbed", keys.values)
	}
	// A stale listing followed by a newer valid publication must preserve it.
	if err := r.prune(ctx, st, maps.Clone(keys.values), nil); err != nil {
		t.Fatal(err)
	}
	if keys.values["old"] != "b.shard.lambda-web.us-east-1.on.aws" {
		t.Fatal("valid reclaimed route removed")
	}
}

func TestRunConvergesStoreRenameAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemStore()
	project := &models.Project{ID: "prj_run", Slug: "before"}
	if err := st.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	r, keys, _ := fixture()
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx, st, 5*time.Millisecond) }()
	waitFor := func(condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for !condition() {
			if time.Now().After(deadline) {
				t.Fatal("route convergence timed out")
			}
			time.Sleep(time.Millisecond)
		}
	}
	exists := func(slug string) bool { keys.mu.Lock(); defer keys.mu.Unlock(); return keys.values[slug] != "" }
	waitFor(func() bool { return exists("before") })
	project.Slug = "after"
	if err := st.UpdateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	waitFor(func() bool { return exists("after") && !exists("before") })
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("route loop did not stop")
	}
}

func TestPruneRetriesWhenSlugIsReclaimedDuringDeletion(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemStore()
	r, keys, functions := fixture()
	oldOrigin := "a.shard.lambda-web.us-east-1.on.aws"
	newOrigin := "b.shard.lambda-web.us-east-1.on.aws"
	keys.values["reused"] = oldOrigin
	functions.domains = map[string]string{"app2it-prj-b": newOrigin}
	keys.beforeDelete = func(k *fakeKeys) {
		if err := st.CreateProject(ctx, &models.Project{ID: "prj_b", Slug: "reused"}); err != nil {
			t.Fatal(err)
		}
		k.values["reused"] = newOrigin
		k.tag++
	}
	if err := r.prune(ctx, st, maps.Clone(keys.values), nil); err != nil {
		t.Fatal(err)
	}
	if keys.values["reused"] != newOrigin {
		t.Fatal("concurrent reclamation lost its route")
	}
}

func TestAppAuthSealKeys(t *testing.T) {
	r, keys, _ := fixture()
	ctx := context.Background()
	first, err := r.AppAuthSealKeys(ctx)
	if err != nil || len(first.Current) != 64 || first.Previous != "" || keys.values[sealKeyName] != first.Current {
		t.Fatalf("first keys = %+v, %v", first, err)
	}
	if first.Current == keys.values[signingKeyName] {
		t.Fatal("the seal key reuses the preview-link key")
	}
	other := &Router{Keys: keys, KVSARN: "arn:kvs", Domain: "example.test"}
	if again, err := other.AppAuthSealKeys(ctx); err != nil || again != first {
		t.Fatalf("a second router read %+v, %v", again, err)
	}
	rotated, err := r.RotateAppAuthSealKey(ctx)
	if err != nil || rotated.Previous != first.Current || rotated.Current == first.Current || len(rotated.Current) != 64 {
		t.Fatalf("rotated = %+v, %v", rotated, err)
	}
	if keys.values[sealKeyName] != rotated.Current || keys.values[previousSealKeyName] != first.Current {
		t.Fatalf("stored after rotation: %v", keys.values)
	}
	if now, _ := r.AppAuthSealKeys(ctx); now != rotated {
		t.Fatalf("cached keys after rotation = %+v", now)
	}
}

func TestDirectRequestsSkipTheEdge(t *testing.T) {
	ctx := context.Background()
	r, _, functions := fixture()
	r.Caller, r.Region = principal("arn:aws:sts::000000000000:assumed-role/app2it-host/i-0abc"), "us-east-1"
	r.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "AKID", SecretAccessKey: "secret", SessionToken: "session"}, nil
	})
	const domain = "id.shard.lambda-web.us-east-1.on.aws"
	if _, err := r.Publish(ctx, "demo", "arn:fn", "fn", "production", domain, deployer.RouteAccess{}); err != nil {
		t.Fatal(err)
	}
	var policy struct {
		Statement []struct {
			Principal map[string]string
			Action    string
			Resource  any
		}
	}
	if err := json.Unmarshal([]byte(functions.policy), &policy); err != nil {
		t.Fatal(err)
	}
	// Only the live, next and preview endpoints, and only for the control plane's role.
	if len(policy.Statement) != 2 || policy.Statement[1].Principal["AWS"] != "arn:aws:iam::000000000000:role/app2it-host" ||
		fmt.Sprint(policy.Statement[1].Resource) != "[arn:fn/endpoint/production arn:fn/endpoint/next arn:fn/endpoint/pv-*]" || policy.Statement[1].Action != "lambda:InvokeWebFunctionEndpoint" {
		t.Fatalf("policy = %s", functions.policy)
	}

	req, _ := http.NewRequest(http.MethodPost, "https://demo.example.test/jobs/a%20b?full=1", nil)
	if err := r.DirectRequest(ctx, "prj_1", "", req); err != nil {
		t.Fatal(err)
	}
	if req.URL.String() != "https://"+domain+"/jobs/a%20b?full=1" || req.Host != domain || req.Header.Get("X-Forwarded-Host") != "demo.example.test" ||
		!strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") || req.Header.Get("Cookie") != "" {
		t.Fatalf("request = %s %v", req.URL, req.Header)
	}
	functions.domains = map[string]string{deployer.FunctionName("prj_1"): "evil.example.com"}
	req, _ = http.NewRequest(http.MethodPost, "https://demo.example.test/", nil)
	if err := r.DirectRequest(ctx, "prj_1", "", req); err == nil || req.Header.Get("Authorization") != "" {
		t.Fatal("signed a request for an unexpected address")
	}
	if got := principal("arn:aws:iam::000000000000:user/ada"); got != "arn:aws:iam::000000000000:user/ada" {
		t.Fatalf("user principal = %s", got)
	}
}
