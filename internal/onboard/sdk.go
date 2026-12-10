package onboard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/sso"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	"github.com/aws/smithy-go"
)

// The AWS calls onboarding makes, as small interfaces so tests can fake
// them. Every one is read-only, apart from the SSO sign-in itself.

// OIDCAPI signs in to IAM Identity Center with the device authorization flow.
type OIDCAPI interface {
	RegisterClient(context.Context, *ssooidc.RegisterClientInput, ...func(*ssooidc.Options)) (*ssooidc.RegisterClientOutput, error)
	StartDeviceAuthorization(context.Context, *ssooidc.StartDeviceAuthorizationInput, ...func(*ssooidc.Options)) (*ssooidc.StartDeviceAuthorizationOutput, error)
	CreateToken(context.Context, *ssooidc.CreateTokenInput, ...func(*ssooidc.Options)) (*ssooidc.CreateTokenOutput, error)
}

// SSOAPI lists accounts and roles and gets short-lived role credentials.
type SSOAPI interface {
	ListAccounts(context.Context, *sso.ListAccountsInput, ...func(*sso.Options)) (*sso.ListAccountsOutput, error)
	ListAccountRoles(context.Context, *sso.ListAccountRolesInput, ...func(*sso.Options)) (*sso.ListAccountRolesOutput, error)
	GetRoleCredentials(context.Context, *sso.GetRoleCredentialsInput, ...func(*sso.Options)) (*sso.GetRoleCredentialsOutput, error)
}

// EKSAPI reads clusters.
type EKSAPI interface {
	ListClusters(context.Context, *eks.ListClustersInput, ...func(*eks.Options)) (*eks.ListClustersOutput, error)
	DescribeCluster(context.Context, *eks.DescribeClusterInput, ...func(*eks.Options)) (*eks.DescribeClusterOutput, error)
	ListAccessEntries(context.Context, *eks.ListAccessEntriesInput, ...func(*eks.Options)) (*eks.ListAccessEntriesOutput, error)
}

// Factory makes AWS clients. SDK is the real one.
type Factory interface {
	OIDC(region string) OIDCAPI
	SSO(region string) SSOAPI
	EKS(cfg aws.Config) EKSAPI
	EC2(cfg aws.Config) EC2API
	SSM(cfg aws.Config) SSMAPI
	STS(cfg aws.Config) STSAPI
}

// SDK is the Factory backed by the AWS SDK for Go v2.
//
// Configs are built by hand rather than with config.LoadDefaultConfig, so
// the user's ~/.aws files, AWS_PROFILE and any access keys in the
// environment are never picked up: every call uses the SSO role chosen in
// Kurix. HTTPS_PROXY is still honoured.
type SDK struct{}

func baseConfig(region string) aws.Config {
	return aws.Config{
		Region:      region,
		HTTPClient:  awshttp.NewBuildableClient(),
		Credentials: aws.AnonymousCredentials{},
	}
}

func (SDK) OIDC(region string) OIDCAPI { return ssooidc.NewFromConfig(baseConfig(region)) }
func (SDK) SSO(region string) SSOAPI   { return sso.NewFromConfig(baseConfig(region)) }
func (SDK) EKS(cfg aws.Config) EKSAPI  { return eks.NewFromConfig(cfg) }
func (SDK) EC2(cfg aws.Config) EC2API  { return ec2Client{newRPC(cfg, "ec2")} }
func (SDK) SSM(cfg aws.Config) SSMAPI  { return ssmClient{newRPC(cfg, "ssm")} }
func (SDK) STS(cfg aws.Config) STSAPI  { return stsClient{newRPC(cfg, "sts")} }

// roleCredentials gets credentials for one account and role from the SSO
// portal with the cached access token. They live in memory only.
type roleCredentials struct {
	sso       SSOAPI
	token     func(context.Context) (string, error)
	accountID string
	role      string
}

func (r roleCredentials) Retrieve(ctx context.Context) (aws.Credentials, error) {
	tok, err := r.token(ctx)
	if err != nil {
		return aws.Credentials{}, err
	}
	out, err := r.sso.GetRoleCredentials(ctx, &sso.GetRoleCredentialsInput{
		AccessToken: aws.String(tok), AccountId: aws.String(r.accountID), RoleName: aws.String(r.role),
	})
	if err != nil {
		if errCode(err) == "UnauthorizedException" {
			// The SSO session ended or was revoked before the token's expiry.
			return aws.Credentials{}, ErrSessionExpired
		}
		return aws.Credentials{}, fmt.Errorf("role %s in %s: %w", r.role, r.accountID, err)
	}
	c := out.RoleCredentials
	if c == nil {
		return aws.Credentials{}, errors.New("SSO returned no role credentials")
	}
	return aws.Credentials{
		AccessKeyID:     aws.ToString(c.AccessKeyId),
		SecretAccessKey: aws.ToString(c.SecretAccessKey),
		SessionToken:    aws.ToString(c.SessionToken),
		Source:          "KurixSSO",
		CanExpire:       true,
		Expires:         time.UnixMilli(c.Expiration),
	}, nil
}

// accountConfig is an aws.Config that signs as the given SSO role.
func accountConfig(region string, creds aws.CredentialsProvider) aws.Config {
	cfg := baseConfig(region)
	cfg.Credentials = creds
	return cfg
}

// errText turns an AWS error into one short line: "AccessDeniedException:
// User is not authorized ..." instead of the SDK's long chain.
func errText(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		msg := ae.ErrorMessage()
		if msg == "" {
			return ae.ErrorCode()
		}
		return ae.ErrorCode() + ": " + msg
	}
	return err.Error()
}

// errCode is the AWS error code, or "".
func errCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}
