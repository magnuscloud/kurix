package onboard

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

type fakeSTS struct{ cfg aws.Config }

func (f fakeSTS) GetCallerIdentity(ctx context.Context) (Identity, error) {
	c, err := f.cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return Identity{}, err
	}
	if c.SecretAccessKey == "bad" {
		return Identity{}, &apiError{Code: "InvalidClientTokenId", Message: "The security token included in the request is invalid."}
	}
	return Identity{Account: "333333333333", Arn: "arn:aws:sts::333333333333:assumed-role/Admin/me"}, nil
}

const (
	kid = "ASIAABCDEFGHIJKLMNOP"
	sec = "abc/def+ghi"
	tok = "IQoJb3JpZ2luX2VjE//tok=="
)

func TestParseSTSFormats(t *testing.T) {
	cases := map[string]string{
		"powershell": "$Env:AWS_ACCESS_KEY_ID=\"" + kid + "\"\r\n$Env:AWS_SECRET_ACCESS_KEY=\"" + sec + "\"\r\n$Env:AWS_SESSION_TOKEN=\"" + tok + "\"\r\n",
		"bash":       "export AWS_ACCESS_KEY_ID=\"" + kid + "\"\nexport AWS_SECRET_ACCESS_KEY=\"" + sec + "\"\nexport AWS_SESSION_TOKEN=\"" + tok + "\"\nexport AWS_DEFAULT_REGION=eu-west-1",
		"cmd":        "set AWS_ACCESS_KEY_ID=" + kid + "\nset AWS_SECRET_ACCESS_KEY=" + sec + "\nset AWS_SESSION_TOKEN=" + tok,
		"ini":        "[123456789012_AdministratorAccess]\naws_access_key_id=" + kid + "\naws_secret_access_key=" + sec + "\naws_session_token=" + tok + "\n\n[other]\naws_access_key_id=ASIAZZZZZZZZZZZZZZZZ",
		"json":       `{"Credentials":{"AccessKeyId":"` + kid + `","SecretAccessKey":"` + sec + `","SessionToken":"` + tok + `","Expiration":"2030-01-02T03:04:05+00:00"}}`,
		"export":     `{"Version":1,"AccessKeyId":"` + kid + `","SecretAccessKey":"` + sec + `","SessionToken":"` + tok + `"}`,
	}
	for name, in := range cases {
		c, err := ParseSTS(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if c.AccessKeyID != kid || c.SecretAccessKey != sec || c.SessionToken != tok {
			t.Errorf("%s: got %+v", name, c)
		}
	}
	if c, _ := ParseSTS(cases["bash"]); c.Region != "eu-west-1" {
		t.Errorf("region = %q", c.Region)
	}
	if c, _ := ParseSTS(cases["json"]); c.Expires.Year() != 2030 {
		t.Errorf("expires = %v", c.Expires)
	}
	for _, bad := range []string{"", "hello", "export AWS_ACCESS_KEY_ID=" + kid, "export AWS_ACCESS_KEY_ID=" + kid + "\nexport AWS_SECRET_ACCESS_KEY=x", "export AWS_ACCESS_KEY_ID=nope\nexport AWS_SECRET_ACCESS_KEY=x"} {
		if _, err := ParseSTS(bad); err == nil {
			t.Errorf("ParseSTS(%q) should fail", bad)
		}
	}
}

func TestVerifyAndStoreSTS(t *testing.T) {
	f := fakeFactory{w: testWorld()}
	c, _ := ParseSTS("aws_access_key_id=" + kid + "\naws_secret_access_key=" + sec + "\naws_session_token=" + tok)
	id, err := VerifySTS(context.Background(), f, c)
	if err != nil || id.Account != "333333333333" {
		t.Fatalf("verify: %v %+v", id, err)
	}
	if _, err := VerifySTS(context.Background(), f, STSCredentials{AccessKeyID: kid, SecretAccessKey: "bad", SessionToken: "t"}); err == nil || !strings.Contains(err.Error(), "did not accept") {
		t.Errorf("bad keys: %v", err)
	}
	if _, err := VerifySTS(context.Background(), f, STSCredentials{AccessKeyID: kid, SecretAccessKey: sec, SessionToken: "t", Expires: time.Now().Add(-time.Minute)}); err != ErrSTSExpired {
		t.Errorf("expired: %v", err)
	}

	p := PathsIn(t.TempDir())
	if err := SaveSTS(p, id.Account, c); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(p.AWSCredentials); fi.Mode().Perm() != 0o600 {
			t.Errorf("credentials file mode %v", fi.Mode())
		}
	}
	got, err := LoadSTS(p, id.Account)
	if err != nil || got.SecretAccessKey != sec || got.SessionToken != tok {
		t.Fatalf("load: %+v %v", got, err)
	}
	creds, err := STSProvider(p, id.Account).Retrieve(context.Background())
	if err != nil || creds.AccessKeyID != kid {
		t.Fatalf("provider: %+v %v", creds, err)
	}
	if err := RemoveSTS(p, id.Account); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.AWSCredentials); !os.IsNotExist(err) {
		t.Error("the credentials file should be gone when no keys are left")
	}
}

func TestSTSAccountConfigAndKubeconfig(t *testing.T) {
	p := PathsIn(t.TempDir())
	acct := STSAccount(Identity{Account: "333333333333", Arn: "arn:aws:iam::333333333333:root"}, "sandbox", STSCredentials{})
	st := &State{Accounts: []Account{acct}, Clusters: []Cluster{{
		ID: "333333333333/us-east-1/kurix-test", AccountID: "333333333333", AccountName: "sandbox", Role: STSRole, Region: "us-east-1",
		Name: "kurix-test", Endpoint: "https://ABC.gr7.us-east-1.eks.amazonaws.com", CAData: caData, Recommended: AccessDirect,
	}}}
	// No SSO at all: configuring an STS cluster must still work.
	if _, err := Configure(p, st, []Selection{{ID: st.Clusters[0].ID}}, Tools{AWS: "aws"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := os.ReadFile(p.AWSConfig)
	if strings.Contains(string(cfg), "sso_session") || !strings.Contains(string(cfg), "[profile kurix-333333333333-sts]\nregion = us-east-1") {
		t.Errorf("aws config:\n%s", cfg)
	}
	kc, _ := os.ReadFile(p.Kubeconfig)
	for _, want := range []string{"AWS_SHARED_CREDENTIALS_FILE", "kurix-333333333333-sts", "sandbox/us-east-1/kurix-test"} {
		if !strings.Contains(string(kc), want) {
			t.Errorf("kubeconfig misses %q", want)
		}
	}
	env := strings.Join(AWSEnv([]string{"AWS_SHARED_CREDENTIALS_FILE=/home/me/.aws/credentials"}, p, st.Clusters[0]), "\n")
	if strings.Contains(env, "/home/me/.aws/credentials") || !strings.Contains(env, "AWS_SHARED_CREDENTIALS_FILE="+p.AWSCredentials) {
		t.Errorf("env: %s", env)
	}
	// An SSO listing keeps the pasted account.
	merged := MergeAccounts([]Account{{ID: "111111111111", Name: "prod", Roles: []string{"ReadOnlyAccess"}}}, st.Accounts, nil)
	if len(merged) != 2 || merged[1].Auth != AuthSTS {
		t.Errorf("merged = %+v", merged)
	}
}

func TestDiscoverWithSTSAccount(t *testing.T) {
	w := testWorld()
	d := &Discoverer{API: fakeFactory{w: w}, Regions: []string{"eu-west-1", "us-east-1"},
		STS: func(id string) aws.CredentialsProvider {
			return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: id, SecretAccessKey: "s"}, nil // fake world keys accounts by key ID
			})
		}}
	res, err := d.Run(context.Background(), []Account{{ID: "111111111111", Name: "prod", Role: STSRole, Auth: AuthSTS}})
	if err != nil || len(res.Clusters) == 0 {
		t.Fatalf("%v %+v", err, res)
	}
	if res.Clusters[0].Role != STSRole {
		t.Errorf("role = %s", res.Clusters[0].Role)
	}
}
