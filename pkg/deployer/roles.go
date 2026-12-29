package deployer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	webtypes "github.com/aws/aws-sdk-go-v2/service/lambdaweb/types"
)

// ExecutionRoles supplies the project-specific role without mutating shared
// deployer configuration. A provider failure must never use the shared role.
type ExecutionRoles interface {
	ForProject(context.Context, string) (string, error)
}

type IAMRolesAPI interface {
	GetRole(context.Context, *iam.GetRoleInput, ...func(*iam.Options)) (*iam.GetRoleOutput, error)
	CreateRole(context.Context, *iam.CreateRoleInput, ...func(*iam.Options)) (*iam.CreateRoleOutput, error)
	PutRolePolicy(context.Context, *iam.PutRolePolicyInput, ...func(*iam.Options)) (*iam.PutRolePolicyOutput, error)
	DeleteRolePolicy(context.Context, *iam.DeleteRolePolicyInput, ...func(*iam.Options)) (*iam.DeleteRolePolicyOutput, error)
	DeleteRole(context.Context, *iam.DeleteRoleInput, ...func(*iam.Options)) (*iam.DeleteRoleOutput, error)
}

type RoleSettings struct {
	Prefix       string
	BoundaryARN  string
	Region       string
	PollInterval time.Duration
}

var rolePrefixPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$`)
var roleProjectPattern = regexp.MustCompile(`^prj_[a-z0-9]+$`)
var accountPattern = regexp.MustCompile(`^[0-9]{12}$`)

func (c RoleSettings) Validate() error {
	boundary, err := arn.Parse(c.BoundaryARN)
	if !rolePrefixPattern.MatchString(c.Prefix) || err != nil || boundary.Service != "iam" || boundary.Region != "" || !accountPattern.MatchString(boundary.AccountID) || !strings.HasPrefix(boundary.Resource, "policy/") || strings.ContainsAny(c.BoundaryARN, "*?${}") {
		return errors.New("project execution roles require a safe prefix (at most 32 chars) and a concrete IAM permissions-boundary ARN")
	}
	if !LaunchRegion(c.Region) {
		return errors.New("project execution roles require a supported Web Functions region")
	}
	return nil
}

// ProjectRoles creates persistent project roles under /app2it/, requiring a
// permissions boundary from the first instant of creation. Existing roles
// with mismatched ownership, boundary or trust are refused, never adopted.
type ProjectRoles struct {
	API      IAMRolesAPI
	Settings RoleSettings
}

const executionTrust = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}`
const executionPolicyName = "app2it-project-logs"

// Delete removes a deleted project's execution role and its inline log
// policy; a role that is already gone is not an error.
func (p *ProjectRoles) Delete(ctx context.Context, projectID string) error {
	if !roleProjectPattern.MatchString(projectID) {
		return errors.New("invalid project ID for execution role")
	}
	name := aws.String(p.Settings.Prefix + FunctionName(projectID))
	var missing *iamtypes.NoSuchEntityException
	// The permission to delete depends on the role's tags, so for a role that is
	// already gone AWS answers AccessDenied, not NoSuchEntity. Look first.
	if _, err := p.API.GetRole(ctx, &iam.GetRoleInput{RoleName: name}); errors.As(err, &missing) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read execution role: %w", err)
	}
	if _, err := p.API.DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: name, PolicyName: aws.String(executionPolicyName)}); err != nil && !errors.As(err, &missing) {
		return fmt.Errorf("delete execution role policy: %w", err)
	}
	if _, err := p.API.DeleteRole(ctx, &iam.DeleteRoleInput{RoleName: name}); err != nil && !errors.As(err, &missing) {
		return fmt.Errorf("delete execution role: %w", err)
	}
	return nil
}

func (p *ProjectRoles) ForProject(ctx context.Context, projectID string) (string, error) {
	if err := p.Settings.Validate(); err != nil {
		return "", err
	}
	if !roleProjectPattern.MatchString(projectID) {
		return "", errors.New("invalid project ID for execution role")
	}
	name := p.Settings.Prefix + FunctionName(projectID)
	if len(name) > 64 {
		return "", errors.New("project execution role name exceeds IAM limit")
	}
	boundary, _ := arn.Parse(p.Settings.BoundaryARN)
	expectedARN := fmt.Sprintf("arn:%s:iam::%s:role/app2it/%s", boundary.Partition, boundary.AccountID, name)
	tags := []iamtypes.Tag{{Key: aws.String("app2it:role-prefix"), Value: aws.String(p.Settings.Prefix)}, {Key: aws.String("app2it:project"), Value: aws.String(projectID)}, {Key: aws.String("app2it:function"), Value: aws.String(FunctionName(projectID))}}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := p.API.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(name)})
	var missing *iamtypes.NoSuchEntityException
	if errors.As(err, &missing) {
		created, createErr := p.API.CreateRole(ctx, &iam.CreateRoleInput{RoleName: aws.String(name), Path: aws.String("/app2it/"), AssumeRolePolicyDocument: aws.String(executionTrust), PermissionsBoundary: aws.String(p.Settings.BoundaryARN), Tags: tags, Description: aws.String("App2it project runtime; project logs only")})
		var exists *iamtypes.EntityAlreadyExistsException
		switch {
		case createErr == nil:
			if created == nil {
				return "", errors.New("IAM returned no created execution role")
			}
			out = &iam.GetRoleOutput{Role: created.Role}
			err = nil
		case errors.As(createErr, &exists):
			err = p.retry(ctx, func() error { out, err = p.API.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(name)}); return err })
		default:
			return "", fmt.Errorf("create project execution role: %w", createErr)
		}
	}
	if err != nil {
		return "", fmt.Errorf("get project execution role: %w", err)
	}
	if out == nil || out.Role == nil {
		return "", errors.New("IAM returned no execution role")
	}
	role := out.Role
	if aws.ToString(role.Arn) != expectedARN || aws.ToString(role.Path) != "/app2it/" || aws.ToString(role.RoleName) != name || role.PermissionsBoundary == nil || aws.ToString(role.PermissionsBoundary.PermissionsBoundaryArn) != p.Settings.BoundaryARN || !validExecutionTrust(aws.ToString(role.AssumeRolePolicyDocument)) {
		return "", errors.New("refusing execution role with unexpected ARN, path, boundary or trust")
	}
	for _, want := range tags {
		found := false
		for _, got := range role.Tags {
			if aws.ToString(got.Key) == aws.ToString(want.Key) && aws.ToString(got.Value) == aws.ToString(want.Value) {
				found = true
			}
		}
		if !found {
			return "", errors.New("refusing execution role owned by another project or installation")
		}
	}
	policy := projectLogPolicy(boundary.Partition, p.Settings.Region, boundary.AccountID, FunctionName(projectID))
	if err := p.retry(ctx, func() error {
		_, err := p.API.PutRolePolicy(ctx, &iam.PutRolePolicyInput{RoleName: aws.String(name), PolicyName: aws.String(executionPolicyName), PolicyDocument: aws.String(policy)})
		return err
	}); err != nil {
		return "", fmt.Errorf("set project execution policy: %w", err)
	}
	return expectedARN, nil
}

func (p *ProjectRoles) retry(ctx context.Context, fn func() error) error {
	for {
		err := fn()
		var missing *iamtypes.NoSuchEntityException
		if !errors.As(err, &missing) {
			return err
		}
		interval := p.Settings.PollInterval
		if interval <= 0 {
			interval = time.Second
		}
		if err := sleep(ctx, interval); err != nil {
			return err
		}
	}
}

func projectLogPolicy(partition, region, account, function string) string {
	base := fmt.Sprintf("arn:%s:logs:%s:%s:log-group:/aws/lambda/web/%s", partition, region, account, function)
	policy := map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{"Effect": "Allow", "Action": []string{"logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"}, "Resource": []string{base + ":*", base + ".local:*"}}}}
	encoded, _ := json.Marshal(policy)
	return string(encoded)
}

func validExecutionTrust(raw string) bool {
	if decoded, err := url.QueryUnescape(raw); err == nil {
		raw = decoded
	}
	var doc map[string]any
	if json.Unmarshal([]byte(raw), &doc) != nil || doc["Version"] != "2012-10-17" {
		return false
	}
	statements, ok := doc["Statement"].([]any)
	if !ok || len(statements) != 1 {
		return false
	}
	statement, ok := statements[0].(map[string]any)
	if !ok || statement["Effect"] != "Allow" {
		return false
	}
	for key := range statement {
		if key != "Sid" && key != "Effect" && key != "Principal" && key != "Action" {
			return false
		}
	}
	if !oneString(statement["Action"], "sts:AssumeRole") {
		return false
	}
	principal, ok := statement["Principal"].(map[string]any)
	return ok && len(principal) == 1 && oneString(principal["Service"], "lambda.amazonaws.com")
}
func oneString(v any, want string) bool {
	if value, ok := v.(string); ok {
		return value == want
	}
	values, ok := v.([]any)
	return ok && len(values) == 1 && values[0] == want
}

// IAM is eventually consistent. Retry only the service's specific validation
// failure about assuming the new execution role, never unrelated validation
// or authorization errors. The caller's deployment deadline always wins.
func retryExecutionRole[T any](ctx context.Context, enabled bool, interval time.Duration, call func(context.Context) (T, error)) (T, error) {
	if !enabled {
		return call(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		out, err := call(ctx)
		var validation *webtypes.ValidationException
		if !errors.As(err, &validation) {
			return out, err
		}
		message := strings.ToLower(aws.ToString(validation.Message))
		if !strings.Contains(message, "role") || !strings.Contains(message, "assum") {
			return out, err
		}
		if sleepErr := sleep(ctx, interval); sleepErr != nil {
			return out, errors.Join(err, sleepErr)
		}
	}
}
