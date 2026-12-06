package logger

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
)

func (f *fakeSubscriptions) PutRetentionPolicy(_ context.Context, in *cloudwatchlogs.PutRetentionPolicyInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutRetentionPolicyOutput, error) {
	f.retention = append(f.retention, in)
	return &cloudwatchlogs.PutRetentionPolicyOutput{}, f.retentionErr
}

func TestRetentionIsSetWithoutAForwarder(t *testing.T) {
	api := &fakeSubscriptions{}
	s := &Subscriptions{API: api, RetentionDays: 90}
	if err := s.Configure(context.Background(), "app2it-prj-demo"); err != nil {
		t.Fatal(err)
	}
	// Lambda keeps each app's logs twice: the regional ".local" group and the
	// home-region copy. Both get the retention.
	want := []string{"/aws/lambda/web/app2it-prj-demo", "/aws/lambda/web/app2it-prj-demo.local"}
	if len(api.groups) != 2 || api.groups[0] != want[0] || api.groups[1] != want[1] {
		t.Fatalf("groups = %v", api.groups)
	}
	if len(api.retention) != 2 {
		t.Fatalf("retention = %+v", api.retention)
	}
	for i, r := range api.retention {
		if aws.ToString(r.LogGroupName) != want[i] || aws.ToInt32(r.RetentionInDays) != 90 {
			t.Fatalf("retention[%d] = %+v", i, r)
		}
	}
	if len(api.filters) != 0 {
		t.Fatal("subscribed without a forwarder")
	}
}

func TestRetentionAndForwarderTogether(t *testing.T) {
	api := &fakeSubscriptions{createErr: &types.ResourceAlreadyExistsException{}}
	s := &Subscriptions{API: api, ForwarderARN: "arn:forwarder", RetentionDays: 30}
	if err := s.Configure(context.Background(), "app2it-prj-old"); err != nil {
		t.Fatal(err)
	}
	if len(api.retention) != 2 || aws.ToInt32(api.retention[1].RetentionInDays) != 30 || len(api.filters) != 1 {
		t.Fatalf("retention %v, filters %v", api.retention, api.filters)
	}
}

func TestNoRetentionKeepsLogsForever(t *testing.T) {
	api := &fakeSubscriptions{}
	s := &Subscriptions{API: api, ForwarderARN: "arn:forwarder"}
	if err := s.Configure(context.Background(), "app2it-prj-demo"); err != nil {
		t.Fatal(err)
	}
	if len(api.retention) != 0 {
		t.Fatal("set a retention with none configured")
	}
}

// An installation upgraded before its Terraform grants PutRetentionPolicy, or
// CreateLogGroup without a forwarder, must keep deploying.
func TestMissingRetentionPermissionDoesNotStopDeploys(t *testing.T) {
	api := &fakeSubscriptions{retentionErr: errors.New("AccessDeniedException")}
	s := &Subscriptions{API: api, RetentionDays: 90}
	if err := s.Configure(context.Background(), "app2it-prj-demo"); err != nil {
		t.Fatalf("retention failure stopped the deploy: %v", err)
	}
	api = &fakeSubscriptions{createErr: errors.New("AccessDeniedException")}
	s = &Subscriptions{API: api, RetentionDays: 90}
	if err := s.Configure(context.Background(), "app2it-prj-demo"); err != nil {
		t.Fatalf("group creation without a forwarder stopped the deploy: %v", err)
	}
	if len(api.retention) != 0 {
		t.Fatal("set retention on a group that couldn't be created")
	}
}
