package deployer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	webtypes "github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
	"github.com/aws/smithy-go"
)

// errRoleGone is AWS's answer when a role to delete no longer exists: the
// permission depends on the role's tags, and there are none to match.
var errRoleGone = &smithy.GenericAPIError{Code: "AccessDenied", Message: "not authorized to perform: iam:DeleteRolePolicy"}

type fakeIAMRoles struct {
	mu       sync.Mutex
	roles    map[string]*iamtypes.Role
	policies map[string]string
	created  []*iam.CreateRoleInput
	putErr   error
}

func (f *fakeIAMRoles) GetRole(_ context.Context, in *iam.GetRoleInput, _ ...func(*iam.Options)) (*iam.GetRoleOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	role := f.roles[aws.ToString(in.RoleName)]
	if role == nil {
		return nil, &iamtypes.NoSuchEntityException{}
	}
	return &iam.GetRoleOutput{Role: role}, nil
}
func (f *fakeIAMRoles) CreateRole(_ context.Context, in *iam.CreateRoleInput, _ ...func(*iam.Options)) (*iam.CreateRoleOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := aws.ToString(in.RoleName)
	if f.roles[name] != nil {
		return nil, &iamtypes.EntityAlreadyExistsException{}
	}
	role := &iamtypes.Role{RoleName: in.RoleName, Path: in.Path, Arn: aws.String("arn:aws:iam::123456789012:role/app2it/" + name), Tags: in.Tags, PermissionsBoundary: &iamtypes.AttachedPermissionsBoundary{PermissionsBoundaryArn: in.PermissionsBoundary}, AssumeRolePolicyDocument: aws.String(url.QueryEscape(aws.ToString(in.AssumeRolePolicyDocument)))}
	f.roles[name] = role
	f.created = append(f.created, in)
	return &iam.CreateRoleOutput{Role: role}, nil
}
func (f *fakeIAMRoles) PutRolePolicy(_ context.Context, in *iam.PutRolePolicyInput, _ ...func(*iam.Options)) (*iam.PutRolePolicyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return nil, f.putErr
	}
	f.policies[aws.ToString(in.RoleName)] = aws.ToString(in.PolicyDocument)
	return &iam.PutRolePolicyOutput{}, nil
}
func (f *fakeIAMRoles) DeleteRolePolicy(_ context.Context, in *iam.DeleteRolePolicyInput, _ ...func(*iam.Options)) (*iam.DeleteRolePolicyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.roles[aws.ToString(in.RoleName)] == nil {
		return nil, errRoleGone
	}
	if _, ok := f.policies[aws.ToString(in.RoleName)]; !ok {
		return nil, &iamtypes.NoSuchEntityException{}
	}
	delete(f.policies, aws.ToString(in.RoleName))
	return &iam.DeleteRolePolicyOutput{}, nil
}
func (f *fakeIAMRoles) DeleteRole(_ context.Context, in *iam.DeleteRoleInput, _ ...func(*iam.Options)) (*iam.DeleteRoleOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := aws.ToString(in.RoleName)
	if f.roles[name] == nil {
		return nil, errRoleGone
	}
	if _, ok := f.policies[name]; ok {
		return nil, &iamtypes.DeleteConflictException{}
	}
	delete(f.roles, name)
	return &iam.DeleteRoleOutput{}, nil
}
func newTestRoles() (*ProjectRoles, *fakeIAMRoles) {
	api := &fakeIAMRoles{roles: map[string]*iamtypes.Role{}, policies: map[string]string{}}
	return &ProjectRoles{API: api, Settings: RoleSettings{Prefix: "app2it-test-runtime-", BoundaryARN: "arn:aws:iam::123456789012:policy/app2it-test-boundary", Region: "us-east-1", PollInterval: time.Millisecond}}, api
}
func TestProjectRolesArePersistentAndSeparate(t *testing.T) {
	p, api := newTestRoles()
	ctx := context.Background()
	a, err := p.ForProject(ctx, "prj_abc")
	if err != nil {
		t.Fatal(err)
	}
	again, err := p.ForProject(ctx, "prj_abc")
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.ForProject(ctx, "prj_def")
	if err != nil {
		t.Fatal(err)
	}
	if a != again || a == b || len(api.created) != 2 {
		t.Fatal("roles not persistent and separate")
	}
	for _, in := range api.created {
		if aws.ToString(in.PermissionsBoundary) != p.Settings.BoundaryARN || aws.ToString(in.Path) != "/app2it/" {
			t.Fatal("role created without mandatory boundary/path")
		}
	}
	policy := api.policies[p.Settings.Prefix+FunctionName("prj_abc")]
	var doc struct {
		Statement []struct{ Action, Resource []string }
	}
	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Statement) != 1 || len(doc.Statement[0].Action) != 3 || len(doc.Statement[0].Resource) != 2 {
		t.Fatal("unexpected privileges")
	}
	for _, resource := range doc.Statement[0].Resource {
		if !strings.Contains(resource, "us-east-1:123456789012:log-group:/aws/lambda/web/app2it-prj-abc") || strings.Contains(resource, "prj-def") {
			t.Fatalf("cross-project resource %s", resource)
		}
	}
}
func TestExistingRoleTamperingFailsClosed(t *testing.T) {
	for _, change := range []string{"boundary", "project", "prefix", "function", "trust", "arn"} {
		t.Run(change, func(t *testing.T) {
			p, api := newTestRoles()
			if _, err := p.ForProject(context.Background(), "prj_abc"); err != nil {
				t.Fatal(err)
			}
			role := api.roles[p.Settings.Prefix+FunctionName("prj_abc")]
			switch change {
			case "boundary":
				role.PermissionsBoundary = nil
			case "trust":
				role.AssumeRolePolicyDocument = aws.String(strings.ReplaceAll(executionTrust, "lambda.amazonaws.com", "ec2.amazonaws.com"))
			case "arn":
				role.Arn = aws.String("arn:aws:iam::999999999999:role/other")
			default:
				for i, tag := range role.Tags {
					if aws.ToString(tag.Key) == "app2it:"+map[string]string{"project": "project", "prefix": "role-prefix", "function": "function"}[change] {
						role.Tags[i].Value = aws.String("other")
					}
				}
			}
			api.policies = map[string]string{}
			if _, err := p.ForProject(context.Background(), "prj_abc"); err == nil {
				t.Fatal("adopted unsafe role")
			}
			if len(api.policies) != 0 {
				t.Fatal("mutated refused role")
			}
		})
	}
}
func TestConcurrentRoleCreation(t *testing.T) {
	p, api := newTestRoles()
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.ForProject(context.Background(), "prj_abc"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(api.created) != 1 {
		t.Fatalf("created %d roles", len(api.created))
	}
}
func TestUnsafeRoleNamesRejected(t *testing.T) {
	p, _ := newTestRoles()
	for _, id := range []string{"prj_*", "prj_a:b", "prj_a/b", "prj_a_b", "other_abc", "prj_" + strings.Repeat("a", 64)} {
		if _, err := p.ForProject(context.Background(), id); err == nil {
			t.Fatalf("accepted project ID %q", id)
		}
	}
}

type roleFunc func(context.Context, string) (string, error)

func (f roleFunc) ForProject(ctx context.Context, id string) (string, error) { return f(ctx, id) }
func TestDeployerUsesRoleOnFirstAndLaterRevisions(t *testing.T) {
	d, api := newDeployer(t, ok)
	d.Roles = roleFunc(func(context.Context, string) (string, error) { return "arn:aws:iam::123456789012:role/project", nil })
	for range 2 {
		if _, err := d.Deploy(context.Background(), request(), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if aws.ToString(api.createdFunction.RevisionConfig.ServiceConfig.ExecutionRoleArn) != "arn:aws:iam::123456789012:role/project" || aws.ToString(api.createdRevision.ServiceConfig.ExecutionRoleArn) != "arn:aws:iam::123456789012:role/project" {
		t.Fatal("shared role used")
	}
	if d.Config.ExecutionRoleARN != "arn:aws:iam::1:role/app2it" {
		t.Fatal("mutated shared deployer config")
	}
}
func TestRoleFailureNeverFallsBack(t *testing.T) {
	d, api := newDeployer(t, ok)
	for _, roleErr := range []error{errors.New("denied"), nil} {
		d.Roles = roleFunc(func(context.Context, string) (string, error) { return "", roleErr })
		if _, err := d.Deploy(context.Background(), request(), io.Discard); err == nil {
			t.Fatal("role failure deployed with fallback")
		}
		if api.createdFunction != nil {
			t.Fatal("created function without project role")
		}
	}
}
func TestIAMPropagationRetryIsSpecificAndBounded(t *testing.T) {
	calls := 0
	_, err := retryExecutionRole(context.Background(), true, time.Millisecond, func(context.Context) (int, error) {
		calls++
		if calls == 1 {
			return 0, &webtypes.ValidationException{Message: aws.String("execution role cannot be assumed")}
		}
		return 1, nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("retry calls=%d err=%v", calls, err)
	}
	calls = 0
	_, err = retryExecutionRole(context.Background(), true, time.Millisecond, func(context.Context) (int, error) {
		calls++
		return 0, &webtypes.ValidationException{Message: aws.String("invalid code")}
	})
	if err == nil || calls != 1 {
		t.Fatal("retried unrelated validation")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err = retryExecutionRole(ctx, true, time.Millisecond, func(context.Context) (int, error) {
		return 0, &webtypes.ValidationException{Message: aws.String("role cannot be assumed")}
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("propagation ignored deployment deadline")
	}
}

func TestProjectRoleDeletion(t *testing.T) {
	p, api := newTestRoles()
	ctx := context.Background()
	if _, err := p.ForProject(ctx, "prj_abc"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // a second delete finds nothing and succeeds
		if err := p.Delete(ctx, "prj_abc"); err != nil {
			t.Fatal(err)
		}
	}
	if len(api.roles) != 0 || len(api.policies) != 0 {
		t.Fatalf("role or policy survived: %v %v", api.roles, api.policies)
	}
	if err := p.Delete(ctx, "../x"); err == nil {
		t.Fatal("invalid project ID accepted")
	}
}
