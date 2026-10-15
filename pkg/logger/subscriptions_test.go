package logger

import (
	"context"
	"errors"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"testing"
)

type fakeSubscriptions struct {
	createErr, putErr error
	groups            []string
	filters           []*cloudwatchlogs.PutSubscriptionFilterInput
}

func (f *fakeSubscriptions) CreateLogGroup(_ context.Context, in *cloudwatchlogs.CreateLogGroupInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogGroupOutput, error) {
	f.groups = append(f.groups, aws.ToString(in.LogGroupName))
	return &cloudwatchlogs.CreateLogGroupOutput{}, f.createErr
}
func (f *fakeSubscriptions) PutSubscriptionFilter(_ context.Context, in *cloudwatchlogs.PutSubscriptionFilterInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutSubscriptionFilterOutput, error) {
	f.filters = append(f.filters, in)
	return &cloudwatchlogs.PutSubscriptionFilterOutput{}, f.putErr
}
func TestSubscriptionExistingGroupAndFailure(t *testing.T) {
	api := &fakeSubscriptions{createErr: &types.ResourceAlreadyExistsException{}}
	s := &Subscriptions{API: api, ForwarderARN: "arn:forwarder"}
	if err := s.Configure(context.Background(), "appit-prj-demo"); err != nil {
		t.Fatal(err)
	}
	filter := api.filters[0]
	if aws.ToString(filter.LogGroupName) != "/aws/lambda/web/appit-prj-demo" || aws.ToString(filter.FilterName) != "appit-runtime" || aws.ToString(filter.DestinationArn) != "arn:forwarder" {
		t.Fatal(filter)
	}
	api.createErr = errors.New("denied")
	if err := s.Configure(context.Background(), "appit-prj-demo"); err == nil || len(api.filters) != 1 {
		t.Fatal("create failure still subscribed")
	}
	if err := s.Configure(context.Background(), "log-forwarder"); err == nil {
		t.Fatal("unmanaged group accepted")
	}
}
