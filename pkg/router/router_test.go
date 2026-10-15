package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/models"
	"github.com/appit-platform/appit/pkg/store"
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
	beforeDelete func(*fakeKeys)
	values       map[string]string
}

func (f *fakeKeys) DescribeKeyValueStore(context.Context, *cloudfrontkeyvaluestore.DescribeKeyValueStoreInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.DescribeKeyValueStoreOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &cloudfrontkeyvaluestore.DescribeKeyValueStoreOutput{ETag: aws.String(fmt.Sprint(f.tag))}, nil
}
func (f *fakeKeys) PutKey(_ context.Context, in *cloudfrontkeyvaluestore.PutKeyInput, _ ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.PutKeyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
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
	if f.missing {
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
	return &Router{Keys: keys, Functions: functions, KVSARN: "arn:kvs", DistributionARN: "arn:distribution", Domain: "example.test"}, keys, functions
}
func TestPublishProtectsOriginAndRetriesConflicts(t *testing.T) {
	r, keys, functions := fixture()
	keys.conflicts = 2
	url, err := r.Publish(context.Background(), "demo", "arn:fn", "appit-demo", "production", "id.shard.lambda-web.us-east-1.on.aws")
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
	if policy.Statement[0].Resource != "arn:fn/endpoint/production" || policy.Statement[0].Condition["StringEquals"]["aws:SourceArn"] != "arn:distribution" {
		t.Fatalf("policy=%s", functions.policy)
	}
	if err := r.Remove(context.Background(), "demo"); err != nil || len(keys.values) != 0 {
		t.Fatalf("remove=%v", err)
	}
}
func TestPolicyFailureNeverPublishes(t *testing.T) {
	r, keys, functions := fixture()
	functions.fail = true
	if _, err := r.Publish(context.Background(), "demo", "arn:fn", "fn", "production", "id.shard.lambda-web.us-east-1.on.aws"); err == nil || len(keys.values) != 0 {
		t.Fatal("failed protection published a route")
	}
}
func TestPublishRejectsUnsafeRoutes(t *testing.T) {
	r, keys, _ := fixture()
	for _, input := range []struct{ slug, domain string }{{"../bad", "id.shard.lambda-web.us-east-1.on.aws"}, {"demo", "169.254.169.254"}, {"demo", "host.example.org"}, {"demo", "id.lambda-web.us-east-1.on.aws:443"}} {
		if _, err := r.Publish(context.Background(), input.slug, "arn:fn", "fn", "production", input.domain); err == nil {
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
			if _, err := r.Publish(context.Background(), fmt.Sprintf("project-%d", i), "arn:fn", "fn", "production", "id.shard.lambda-web.us-east-1.on.aws"); err != nil {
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
	program := `const vm=require('vm');const assert=require('assert');let source='';process.stdin.on('data',chunk=>source+=chunk);process.stdin.on('end',async()=>{
let origin=null;const cf={kvs:()=>({get:async key=>{if(key!=='demo')throw Error('missing');return 'id.shard.lambda-web.us-east-1.on.aws'}}),updateRequestOrigin:value=>origin=value};
const sandbox={cf};vm.createContext(sandbox);vm.runInContext(source.replace("import cf from 'cloudfront';",'').replace('__APPIT_DOMAIN__',JSON.stringify('example.test')),sandbox);
for(const host of ['other.test','evil.demo.example.test','unknown.example.test','demo.example.test:443']){const out=await sandbox.handler({request:{headers:{host:{value:host}}}});assert.equal(out.statusCode,404);assert.equal(origin,null)}
const request={headers:{host:{value:'DEMO.EXAMPLE.TEST'},authorization:{value:'Bearer user-token'}}};
const out=await sandbox.handler({request});assert.equal(out,request);assert.equal(origin.domainName,'id.shard.lambda-web.us-east-1.on.aws');assert.equal(origin.hostHeader,undefined);assert.equal(origin.sni,undefined);assert.equal(origin.customOriginConfig,undefined);assert.equal(out.headers['x-forwarded-host'].value,'demo.example.test');assert.equal(out.headers.authorization.value,'Bearer user-token');assert.equal(origin.originAccessControlConfig,undefined);
console.log('edge cases passed');});`
	cmd := exec.Command("node", "-e", program)
	cmd.Stdin = strings.NewReader(string(source))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("edge test: %v\n%s", err, out)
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
	value, ok := f.values[aws.ToString(in.Key)]
	if !ok {
		return nil, &kvstypes.ResourceNotFoundException{}
	}
	return &cloudfrontkeyvaluestore.GetKeyOutput{Value: aws.String(value)}, nil
}
func (f *fakeKeys) ListKeys(context.Context, *cloudfrontkeyvaluestore.ListKeysInput, ...func(*cloudfrontkeyvaluestore.Options)) (*cloudfrontkeyvaluestore.ListKeysOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &cloudfrontkeyvaluestore.ListKeysOutput{}
	for key, value := range f.values {
		out.Items = append(out.Items, kvstypes.ListKeysResponseListItem{Key: aws.String(key), Value: aws.String(value)})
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
	functions.domains = map[string]string{"appit-prj-a": "a.shard.lambda-web.us-east-1.on.aws", "appit-prj-b": "b.shard.lambda-web.us-east-1.on.aws"}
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
	if err := r.prune(ctx, st); err != nil {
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
	functions.domains = map[string]string{"appit-prj-b": newOrigin}
	keys.beforeDelete = func(k *fakeKeys) {
		if err := st.CreateProject(ctx, &models.Project{ID: "prj_b", Slug: "reused"}); err != nil {
			t.Fatal(err)
		}
		k.values["reused"] = newOrigin
		k.tag++
	}
	if err := r.prune(ctx, st); err != nil {
		t.Fatal(err)
	}
	if keys.values["reused"] != newOrigin {
		t.Fatal("concurrent reclamation lost its route")
	}
}
