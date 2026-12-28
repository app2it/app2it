package buildvm

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/app2it/app2it/pkg/builder"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
)

type EC2API interface {
	RunInstances(context.Context, *ec2.RunInstancesInput, ...func(*ec2.Options)) (*ec2.RunInstancesOutput, error)
	DescribeInstances(context.Context, *ec2.DescribeInstancesInput, ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
	ModifyInstanceMetadataOptions(context.Context, *ec2.ModifyInstanceMetadataOptionsInput, ...func(*ec2.Options)) (*ec2.ModifyInstanceMetadataOptionsOutput, error)
	TerminateInstances(context.Context, *ec2.TerminateInstancesInput, ...func(*ec2.Options)) (*ec2.TerminateInstancesOutput, error)
}

type Config struct {
	Installation    string
	AMI             string
	InstanceType    string
	SubnetID        string
	SecurityGroupID string
	DiskGiB         int32
	WorkspaceLimit  int64
	ProxyURL        string
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func (c Config) Validate() error {
	if !identifier.MatchString(c.Installation) || c.AMI == "" || c.InstanceType == "" || c.SubnetID == "" || c.SecurityGroupID == "" {
		return errors.New("EC2 builds require installation, AMI, instance type, subnet and security group")
	}
	if c.DiskGiB < 16 || c.DiskGiB > 100 {
		return errors.New("EC2 build disk must be 16–100 GiB")
	}
	if c.WorkspaceLimit <= 0 || c.WorkspaceLimit > DefaultWorkspaceLimit || c.WorkspaceLimit >= int64(c.DiskGiB)<<30 {
		return errors.New("EC2 workspace limit must be positive, at most 10 GiB, and smaller than the disk")
	}
	if err := validateProxy(c.ProxyURL); err != nil {
		return err
	}
	return nil
}

// Remote authenticates to one VM with per-attempt keys. Implementations must
// honor ctx, bound output extraction and never log job environment values.
type Remote interface {
	Ready(context.Context, string, Credentials) error
	Build(context.Context, string, Credentials, builder.BuildSpec, io.Writer, int64, string) error
}

type Executor struct {
	API          EC2API
	Config       Config
	Remote       Remote
	PollInterval time.Duration
}

func (e *Executor) interval() time.Duration {
	if e.PollInterval > 0 {
		return e.PollInterval
	}
	return 2 * time.Second
}

func (e *Executor) Run(ctx context.Context, spec builder.BuildSpec, logs io.Writer) (err error) {
	if err := e.Config.Validate(); err != nil {
		return err
	}
	if !identifier.MatchString(spec.ProjectID) || !identifier.MatchString(spec.DeploymentID) {
		return errors.New("EC2 build requires project and deployment IDs")
	}
	if builder.IsPython(spec.Runtime) {
		return errors.New("Python apps can't be built on EC2 build machines; the installation needs CodeBuild or container builds")
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > time.Hour {
		return errors.New("EC2 builds require a deadline of at most one hour")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	credentials, err := newCredentials()
	if err != nil {
		return err
	}
	attempt := "app2it-build-" + credentials.ID
	tags := []types.Tag{
		{Key: aws.String("app2it:installation"), Value: aws.String(e.Config.Installation)},
		{Key: aws.String("app2it:purpose"), Value: aws.String("build")},
		{Key: aws.String("app2it:attempt"), Value: aws.String(attempt)},
		{Key: aws.String("app2it:project"), Value: aws.String(spec.ProjectID)},
		{Key: aws.String("app2it:deployment"), Value: aws.String(spec.DeploymentID)},
		{Key: aws.String("app2it:expires"), Value: aws.String(strconv.FormatInt(deadline.Unix(), 10))},
	}
	// No instance profile, key pair or shared credentials. User data contains
	// only per-attempt SSH material, never project env, source or platform tokens.
	request := &ec2.RunInstancesInput{
		ImageId: aws.String(e.Config.AMI), InstanceType: types.InstanceType(e.Config.InstanceType), MinCount: aws.Int32(1), MaxCount: aws.Int32(1), ClientToken: aws.String(attempt),
		NetworkInterfaces:                 []types.InstanceNetworkInterfaceSpecification{{DeviceIndex: aws.Int32(0), SubnetId: aws.String(e.Config.SubnetID), Groups: []string{e.Config.SecurityGroupID}, AssociatePublicIpAddress: aws.Bool(false), DeleteOnTermination: aws.Bool(true)}},
		MetadataOptions:                   &types.InstanceMetadataOptionsRequest{HttpEndpoint: types.InstanceMetadataEndpointStateEnabled, HttpTokens: types.HttpTokensStateRequired, HttpPutResponseHopLimit: aws.Int32(1), HttpProtocolIpv6: types.InstanceMetadataProtocolStateDisabled, InstanceMetadataTags: types.InstanceMetadataTagsStateDisabled},
		BlockDeviceMappings:               []types.BlockDeviceMapping{{DeviceName: aws.String("/dev/xvda"), Ebs: &types.EbsBlockDevice{Encrypted: aws.Bool(true), DeleteOnTermination: aws.Bool(true), VolumeSize: aws.Int32(e.Config.DiskGiB), VolumeType: types.VolumeTypeGp3}}},
		TagSpecifications:                 []types.TagSpecification{{ResourceType: types.ResourceTypeInstance, Tags: tags}, {ResourceType: types.ResourceTypeVolume, Tags: tags}, {ResourceType: types.ResourceTypeNetworkInterface, Tags: tags}},
		UserData:                          aws.String(base64.StdEncoding.EncodeToString([]byte(bootstrap(credentials)))),
		InstanceInitiatedShutdownBehavior: types.ShutdownBehaviorTerminate,
	}
	fmt.Fprintln(logs, "# launching disposable EC2 build instance")
	// Register cleanup even if RunInstances returns an ambiguous error. Retry
	// discovery by the unique attempt tag; the periodic reaper is the backstop.
	var id string
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var cleanupErr error
		if id != "" {
			_, cleanupErr = e.API.TerminateInstances(cleanupCtx, &ec2.TerminateInstancesInput{InstanceIds: []string{id}})
		} else {
			cleanupErr = e.cleanupAttempt(cleanupCtx, attempt)
		}
		if cleanupErr != nil {
			fmt.Fprintln(logs, "# VM cleanup failed; the orphan reaper will retry")
			err = errors.Join(err, fmt.Errorf("terminate build VM: %w", cleanupErr))
		}
	}()
	launched, err := e.API.RunInstances(ctx, request)
	if err != nil {
		return fmt.Errorf("launch build VM: %w", err)
	}
	if len(launched.Instances) != 1 || aws.ToString(launched.Instances[0].InstanceId) == "" {
		return errors.New("EC2 did not return one build instance")
	}
	id = aws.ToString(launched.Instances[0].InstanceId)
	remote := e.Remote
	if remote == nil {
		remote = SSHRemote{}
	}
	var address string
	if err := poll(ctx, e.interval(), func() (bool, error) {
		instance, err := e.describe(ctx, id)
		if notYetVisible(err) {
			return false, nil // keep waiting; the build deadline still bounds this
		}
		if err != nil {
			return false, err
		}
		if instance.State != nil && (instance.State.Name == types.InstanceStateNameTerminated || instance.State.Name == types.InstanceStateNameShuttingDown) {
			return false, errors.New("build VM terminated before readiness")
		}
		if instance.IamInstanceProfile != nil || aws.ToString(instance.PublicIpAddress) != "" {
			return false, errors.New("build VM has forbidden credentials or public address")
		}
		address = aws.ToString(instance.PrivateIpAddress)
		if net.ParseIP(address) == nil || instance.State == nil || instance.State.Name != types.InstanceStateNameRunning {
			return false, nil
		}
		// Readiness sends no source, job env or secrets.
		readyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return remote.Ready(readyCtx, address, credentials) == nil, nil
	}); err != nil {
		return fmt.Errorf("wait for build VM: %w", err)
	}
	if _, err := e.API.ModifyInstanceMetadataOptions(ctx, &ec2.ModifyInstanceMetadataOptionsInput{InstanceId: aws.String(id), HttpEndpoint: types.InstanceMetadataEndpointStateDisabled}); err != nil {
		return fmt.Errorf("disable build metadata: %w", err)
	}
	if err := poll(ctx, e.interval(), func() (bool, error) {
		instance, err := e.describe(ctx, id)
		if err != nil {
			return false, err
		}
		return instance.MetadataOptions != nil && instance.MetadataOptions.State == types.InstanceMetadataOptionsStateApplied && instance.MetadataOptions.HttpEndpoint == types.InstanceMetadataEndpointStateDisabled, nil
	}); err != nil {
		return fmt.Errorf("confirm disabled metadata: %w", err)
	}
	fmt.Fprintln(logs, "# VM ready; metadata disabled; transferring build")
	return remote.Build(ctx, address, credentials, spec, logs, e.Config.WorkspaceLimit, e.Config.ProxyURL)
}

func (e *Executor) describe(ctx context.Context, id string) (types.Instance, error) {
	out, err := e.API.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{id}})
	if err != nil {
		return types.Instance{}, err
	}
	for _, r := range out.Reservations {
		for _, i := range r.Instances {
			if aws.ToString(i.InstanceId) == id {
				return i, nil
			}
		}
	}
	return types.Instance{}, errInstanceMissing
}

var errInstanceMissing = errors.New("build instance missing from EC2 response")

// notYetVisible reports EC2's eventual consistency: a just-launched instance can
// briefly be unknown to DescribeInstances.
func notYetVisible(err error) bool {
	var api smithy.APIError
	return errors.Is(err, errInstanceMissing) || (errors.As(err, &api) && api.ErrorCode() == "InvalidInstanceID.NotFound")
}

func (e *Executor) filters() []types.Filter {
	return []types.Filter{
		{Name: aws.String("tag:app2it:installation"), Values: []string{e.Config.Installation}},
		{Name: aws.String("tag:app2it:purpose"), Values: []string{"build"}},
		{Name: aws.String("instance-state-name"), Values: []string{"pending", "running", "stopping", "stopped"}},
	}
}

func (e *Executor) cleanupAttempt(ctx context.Context, attempt string) error {
	filters := append(e.filters(), types.Filter{Name: aws.String("tag:app2it:attempt"), Values: []string{attempt}})
	return e.terminateMatching(ctx, filters, func(i types.Instance) bool { return tag(i, "app2it:attempt") == attempt })
}

// Reap terminates expired instances from this installation only. The expiry
// tag survives controller crashes, including ambiguous RunInstances responses.
func (e *Executor) Reap(ctx context.Context, now time.Time) error {
	if e.Config.Installation == "" {
		return errors.New("missing installation for VM reaper")
	}
	return e.terminateMatching(ctx, e.filters(), func(i types.Instance) bool {
		expiry, err := strconv.ParseInt(tag(i, "app2it:expires"), 10, 64)
		return err == nil && expiry <= now.Unix()
	})
}

func tag(i types.Instance, key string) string {
	for _, t := range i.Tags {
		if aws.ToString(t.Key) == key {
			return aws.ToString(t.Value)
		}
	}
	return ""
}
func (e *Executor) terminateMatching(ctx context.Context, filters []types.Filter, match func(types.Instance) bool) error {
	var token *string
	for {
		out, err := e.API.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: filters, NextToken: token})
		if err != nil {
			return err
		}
		var ids []string
		for _, r := range out.Reservations {
			for _, i := range r.Instances {
				// Also verify tags locally, even with a fake or misbehaving filter.
				if aws.ToString(i.InstanceId) != "" && tag(i, "app2it:installation") == e.Config.Installation && tag(i, "app2it:purpose") == "build" && match(i) {
					ids = append(ids, aws.ToString(i.InstanceId))
				}
			}
		}
		if len(ids) > 0 {
			if _, err := e.API.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: ids}); err != nil {
				return err
			}
		}
		token = out.NextToken
		if aws.ToString(token) == "" {
			return nil
		}
	}
}

// RunReaper must outlive builds and runs independently of queue consumption.
func (e *Executor) RunReaper(ctx context.Context) {
	for {
		reapCtx, cancel := context.WithTimeout(ctx, time.Minute)
		err := e.Reap(reapCtx, time.Now())
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("[buildvm] reap: %v", err)
		}
		if err := wait(ctx, time.Minute); err != nil {
			return
		}
	}
}
func poll(ctx context.Context, interval time.Duration, fn func() (bool, error)) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		done, err := fn()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if err := wait(ctx, interval); err != nil {
			return err
		}
	}
}
func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ReplaceWorkspace publishes only after SSH success and full validation.
func ReplaceWorkspace(src, stage string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(src, entry.Name())); err != nil {
			return err
		}
	}
	entries, err = os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.Rename(filepath.Join(stage, entry.Name()), filepath.Join(src, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// Ready proves the EC2 API is reachable and accepts this installation's
// credentials, using the DescribeInstances permission builds already need
// (platform health). It does not prove that launches will succeed.
func (e *Executor) Ready(ctx context.Context) error {
	if e.Config.Installation == "" {
		return errors.New("missing installation for build instances")
	}
	_, err := e.API.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: e.filters(), MaxResults: aws.Int32(5)})
	if err != nil {
		return fmt.Errorf("describe build instances: %w", err)
	}
	return nil
}
