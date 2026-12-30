package awsread

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/rds"

	"github.com/Soo-de/suiro/internal/model"
)

// EC2 is the part of the EC2 API a read calls.
type EC2 interface {
	ec2.DescribeVpcsAPIClient
	ec2.DescribeSubnetsAPIClient
	ec2.DescribeRouteTablesAPIClient
	ec2.DescribeSecurityGroupsAPIClient
	ec2.DescribeNetworkAclsAPIClient
	ec2.DescribeNetworkInterfacesAPIClient
	ec2.DescribeNatGatewaysAPIClient
	ec2.DescribeInstancesAPIClient
}

// RDS is the part of the RDS API a read calls.
type RDS interface {
	rds.DescribeDBInstancesAPIClient
}

// EKS is the part of the EKS API a read calls.
type EKS interface {
	eks.DescribeClusterAPIClient
	eks.ListNodegroupsAPIClient
	eks.DescribeNodegroupAPIClient
	eks.DescribeAddonAPIClient
	eks.ListFargateProfilesAPIClient
	eks.DescribeFargateProfileAPIClient
}

// Clients are the API clients that read one source.
type Clients struct {
	EC2 EC2
	RDS RDS
	EKS EKS
}

const maxAttempts = 5

// SDKClients returns, per source, the SDK's clients of cfg in the source's
// region. A call is tried at most 5 times, and a failure to fetch credentials
// is ErrCredentials, without the provider's error. Credentials are cached.
func SDKClients(cfg aws.Config) func(model.AWSSource) Clients {
	cfg = cfg.Copy()
	cfg.RetryMaxAttempts = maxAttempts
	// Built once, so every read shares the connections.
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = awshttp.NewBuildableClient()
	}
	if cfg.Credentials != nil {
		cache, ok := cfg.Credentials.(*aws.CredentialsCache)
		if !ok {
			cache = aws.NewCredentialsCache(cfg.Credentials)
		}
		cfg.Credentials = ownCredentials{cache}
	}
	return func(src model.AWSSource) Clients {
		regional := cfg.Copy()
		regional.Region = src.Region
		return Clients{
			EC2: ec2.NewFromConfig(regional),
			RDS: rds.NewFromConfig(regional),
			EKS: eks.NewFromConfig(regional),
		}
	}
}

// ownCredentials drops a provider's error: a denied STS call would otherwise
// read as a missing permission of the call that needed the credentials.
type ownCredentials struct{ *aws.CredentialsCache }

func (c ownCredentials) Retrieve(ctx context.Context) (aws.Credentials, error) {
	creds, err := c.CredentialsCache.Retrieve(ctx)
	switch {
	case err == nil:
		return creds, nil
	case ctx.Err() != nil:
		return aws.Credentials{}, ctx.Err()
	}
	return aws.Credentials{}, ErrCredentials
}
