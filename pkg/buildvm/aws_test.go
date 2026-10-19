package buildvm

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/appit-platform/appit/pkg/builder"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// TestRealEC2Build creates a billable instance only on explicit opt-in. It
// requires a reviewed network, baked AMI and least-privilege controller role.
func TestRealEC2Build(t *testing.T) {
	if os.Getenv("APPIT_TEST_EC2") != "1" {
		t.Skip("set APPIT_TEST_EC2=1 with BUILD_EC2_* settings for the billable AWS test")
	}
	disk, err := strconv.Atoi(os.Getenv("BUILD_EC2_DISK_GIB"))
	if err != nil {
		t.Fatal("set BUILD_EC2_DISK_GIB")
	}
	c := Config{Installation: os.Getenv("BUILD_EC2_INSTALLATION"), AMI: os.Getenv("BUILD_EC2_AMI"), InstanceType: os.Getenv("BUILD_EC2_INSTANCE_TYPE"), SubnetID: os.Getenv("BUILD_EC2_SUBNET_ID"), SecurityGroupID: os.Getenv("BUILD_EC2_SECURITY_GROUP_ID"), DiskGiB: int32(disk), WorkspaceLimit: 64 << 20, ProxyURL: os.Getenv("BUILD_EC2_PROXY_URL")}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e := &Executor{API: ec2.NewFromConfig(cfg), Config: c}
	dir := t.TempDir()
	// No real project secrets: check transport without granting tenant access.
	os.WriteFile(filepath.Join(dir, "source.txt"), []byte("appit EC2 acceptance\n"), 0600)
	var logs bytes.Buffer
	spec := builder.BuildSpec{ProjectID: "prj_test_ec2", DeploymentID: "dep_test_" + strconv.FormatInt(time.Now().UnixNano(), 10), Dir: dir, Env: []string{"BUILD_TEST_SECRET=sent-only-over-ssh"}, Steps: []builder.Step{{Name: "verify", Cmd: []string{"sh", "-c", `test "$(uname -m)" = aarch64 && test "$(id -u)" != 0 && test -z "$AWS_ACCESS_KEY_ID" && test -z "$AWS_SESSION_TOKEN" && node -e 'if(process.versions.node.split(".")[0]!=="24")process.exit(1)' && test "$BUILD_TEST_SECRET" = sent-only-over-ssh && cp source.txt output.txt && echo vm-build-ok`}}}}
	if err := e.Run(ctx, spec, &logs); err != nil {
		t.Fatalf("EC2 build: %v\n%s", err, logs.String())
	}
	b, err := os.ReadFile(filepath.Join(dir, "output.txt"))
	if err != nil || string(b) != "appit EC2 acceptance\n" {
		t.Fatalf("output %q: %v", b, err)
	}
	if !strings.Contains(logs.String(), "vm-build-ok") {
		t.Fatal("live logs missing")
	}
	// Termination acceptance is not enough: wait until EC2 reports no remaining
	// pending/running/stopping/stopped instances for this attempt's deployment.
	if err := poll(ctx, 2*time.Second, func() (bool, error) {
		filters := append(e.filters(), types.Filter{Name: aws.String("tag:appit:deployment"), Values: []string{spec.DeploymentID}})
		out, err := e.API.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: filters})
		if err != nil {
			return false, err
		}
		for _, r := range out.Reservations {
			if len(r.Instances) > 0 {
				return false, nil
			}
		}
		return true, nil
	}); err != nil {
		t.Fatalf("instance termination not confirmed: %v", err)
	}
}
