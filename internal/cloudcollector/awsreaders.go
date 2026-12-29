package cloudcollector

import (
	"context"
	"errors"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

// roleSessionName names cloud-collector's sessions in the target account's CloudTrail.
const roleSessionName = "suiro-cloud-collector"

// AWSReader reads the VPC of one aws source, as awsread.Reader.Read does.
type AWSReader interface {
	Read(context.Context, model.Source) (awsread.Result, error)
}

// AWSReaders reads each aws source with the identity of its environment. It is
// immutable after NewAWSReaders and safe for concurrent use.
type AWSReaders struct {
	own    *awsread.Reader
	byRole map[string]*awsread.Reader // environment → the reader of its role
}

var _ AWSReader = (*AWSReaders)(nil)

// NewAWSReaders returns readers over cfg: an environment in roles is read with
// the keys of that role, assumed through STS from cfg's identity, and any
// other with cfg's own. It errors on roles with no cfg.Region and on a timeout
// that is not positive.
func NewAWSReaders(cfg aws.Config, roles map[string]string, timeout time.Duration) (*AWSReaders, error) {
	if len(roles) > 0 && cfg.Region == "" {
		return nil, errors.New("cloudcollector: assuming a role needs a region: set AWS_REGION")
	}
	cfg = cfg.Copy()
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = awshttp.NewBuildableClient() // one for every identity
	}
	reader := func(c aws.Config) (*awsread.Reader, error) {
		return awsread.NewReader(awsread.Config{Clients: awsread.SDKClients(c), ReadTimeout: timeout})
	}
	own, err := reader(cfg)
	if err != nil {
		return nil, err
	}
	r := &AWSReaders{own: own, byRole: make(map[string]*awsread.Reader, len(roles))}
	assume := sts.NewFromConfig(cfg)
	for environment, arn := range roles {
		c := cfg.Copy()
		c.Credentials = aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(assume, arn,
			func(o *stscreds.AssumeRoleOptions) { o.RoleSessionName = roleSessionName }))
		if r.byRole[environment], err = reader(c); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Read reads src as awsread.Reader does, as the identity of src.Environment.
func (r *AWSReaders) Read(ctx context.Context, src model.Source) (awsread.Result, error) {
	reader, ok := r.byRole[src.Environment]
	if !ok {
		reader = r.own
	}
	return reader.Read(ctx, src)
}
