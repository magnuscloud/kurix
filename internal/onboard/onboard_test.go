package onboard

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/sso"
	ssotypes "github.com/aws/aws-sdk-go-v2/service/sso/types"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
	"k8s.io/client-go/tools/clientcmd"
)

// ---- fakes ----------------------------------------------------------------

type fakeOIDC struct {
	mu         sync.Mutex
	pending    int // CreateToken answers "pending" this many times
	refreshed  int
	refreshErr error // when set, refreshing fails with it
}

func (f *fakeOIDC) RegisterClient(context.Context, *ssooidc.RegisterClientInput, ...func(*ssooidc.Options)) (*ssooidc.RegisterClientOutput, error) {
	return &ssooidc.RegisterClientOutput{ClientId: aws.String("cid"), ClientSecret: aws.String("csecret"), ClientSecretExpiresAt: time.Now().Add(90 * 24 * time.Hour).Unix()}, nil
}

func (f *fakeOIDC) StartDeviceAuthorization(_ context.Context, in *ssooidc.StartDeviceAuthorizationInput, _ ...func(*ssooidc.Options)) (*ssooidc.StartDeviceAuthorizationOutput, error) {
	return &ssooidc.StartDeviceAuthorizationOutput{
		DeviceCode: aws.String("dev"), UserCode: aws.String("ABCD-EFGH"), ExpiresIn: 600, Interval: 1,
		VerificationUri:         aws.String("https://device.sso.eu-west-1.amazonaws.com/"),
		VerificationUriComplete: aws.String("https://device.sso.eu-west-1.amazonaws.com/?user_code=ABCD-EFGH"),
	}, nil
}

func (f *fakeOIDC) CreateToken(_ context.Context, in *ssooidc.CreateTokenInput, _ ...func(*ssooidc.Options)) (*ssooidc.CreateTokenOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if aws.ToString(in.GrantType) == "refresh_token" {
		f.refreshed++
		if f.refreshErr != nil {
			return nil, f.refreshErr
		}
		return &ssooidc.CreateTokenOutput{AccessToken: aws.String("access-2"), ExpiresIn: 3600}, nil
	}
	if f.pending > 0 {
		f.pending--
		return nil, &oidctypes.AuthorizationPendingException{}
	}
	return &ssooidc.CreateTokenOutput{AccessToken: aws.String("access-1"), ExpiresIn: 3600, RefreshToken: aws.String("refresh-1")}, nil
}

type fakeSSO struct{}

func (fakeSSO) ListAccounts(_ context.Context, in *sso.ListAccountsInput, _ ...func(*sso.Options)) (*sso.ListAccountsOutput, error) {
	if in.NextToken == nil {
		return &sso.ListAccountsOutput{AccountList: []ssotypes.AccountInfo{{AccountId: aws.String("111111111111"), AccountName: aws.String("prod")}}, NextToken: aws.String("p2")}, nil
	}
	return &sso.ListAccountsOutput{AccountList: []ssotypes.AccountInfo{{AccountId: aws.String("222222222222"), AccountName: aws.String("dev")}}}, nil
}

func (fakeSSO) ListAccountRoles(_ context.Context, in *sso.ListAccountRolesInput, _ ...func(*sso.Options)) (*sso.ListAccountRolesOutput, error) {
	return &sso.ListAccountRolesOutput{RoleList: []ssotypes.RoleInfo{{RoleName: aws.String("AdministratorAccess")}, {RoleName: aws.String("ReadOnlyAccess")}}}, nil
}

func (fakeSSO) GetRoleCredentials(_ context.Context, in *sso.GetRoleCredentialsInput, _ ...func(*sso.Options)) (*sso.GetRoleCredentialsOutput, error) {
	// The account ID travels in the access key so the fakes below can tell
	// accounts apart.
	return &sso.GetRoleCredentialsOutput{RoleCredentials: &ssotypes.RoleCredentials{
		AccessKeyId: in.AccountId, SecretAccessKey: aws.String("s"), SessionToken: aws.String("t"), Expiration: time.Now().Add(time.Hour).UnixMilli(),
	}}, nil
}

var caData = base64.StdEncoding.EncodeToString([]byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"))

// world is the fake AWS: clusters and instances per account and region.
type world struct {
	clusters  map[string][]ekstypes.Cluster // key: account/region
	instances map[string][]Instance
	online    map[string]bool
	entries   map[string][]string // cluster name -> principal ARNs
}

func account(ctx context.Context, cfg aws.Config) string {
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		panic(err)
	}
	return c.AccessKeyID
}

type fakeEKS struct {
	w   *world
	cfg aws.Config
}

func (f fakeEKS) ListClusters(ctx context.Context, _ *eks.ListClustersInput, _ ...func(*eks.Options)) (*eks.ListClustersOutput, error) {
	var names []string
	for _, c := range f.w.clusters[account(ctx, f.cfg)+"/"+f.cfg.Region] {
		names = append(names, aws.ToString(c.Name))
	}
	return &eks.ListClustersOutput{Clusters: names}, nil
}

func (f fakeEKS) DescribeCluster(ctx context.Context, in *eks.DescribeClusterInput, _ ...func(*eks.Options)) (*eks.DescribeClusterOutput, error) {
	for _, c := range f.w.clusters[account(ctx, f.cfg)+"/"+f.cfg.Region] {
		if aws.ToString(c.Name) == aws.ToString(in.Name) {
			c := c
			return &eks.DescribeClusterOutput{Cluster: &c}, nil
		}
	}
	return nil, &ekstypes.ResourceNotFoundException{}
}

func (f fakeEKS) ListAccessEntries(_ context.Context, in *eks.ListAccessEntriesInput, _ ...func(*eks.Options)) (*eks.ListAccessEntriesOutput, error) {
	return &eks.ListAccessEntriesOutput{AccessEntries: f.w.entries[aws.ToString(in.ClusterName)]}, nil
}

type fakeEC2 struct {
	w   *world
	cfg aws.Config
}

func (f fakeEC2) DescribeRegions(context.Context) ([]string, error) {
	return []string{"us-east-1", "eu-west-1"}, nil
}

func (f fakeEC2) DescribeInstances(ctx context.Context) ([]Instance, error) {
	return f.w.instances[account(ctx, f.cfg)+"/"+f.cfg.Region], nil
}

type fakeSSM struct{ w *world }

func (f fakeSSM) PingStatuses(context.Context) (map[string]string, error) {
	out := map[string]string{}
	for id, on := range f.w.online {
		out[id] = "ConnectionLost"
		if on {
			out[id] = "Online"
		}
	}
	return out, nil
}

type fakeFactory struct {
	w    *world
	oidc *fakeOIDC
}

func (f fakeFactory) OIDC(string) OIDCAPI       { return f.oidc }
func (f fakeFactory) SSO(string) SSOAPI         { return fakeSSO{} }
func (f fakeFactory) EKS(cfg aws.Config) EKSAPI { return fakeEKS{f.w, cfg} }
func (f fakeFactory) EC2(cfg aws.Config) EC2API { return fakeEC2{f.w, cfg} }
func (f fakeFactory) SSM(cfg aws.Config) SSMAPI { return fakeSSM{f.w} }
func (f fakeFactory) STS(cfg aws.Config) STSAPI { return fakeSTS{cfg} }

type kv [2]string

func tag(k, v string) kv { return kv{k, v} }

func inst(id, vpc, state string, tags ...kv) Instance {
	in := Instance{ID: id, VpcID: vpc, PrivateIP: "10.0.0.1", State: state, Tags: map[string]string{}}
	for _, t := range tags {
		in.Tags[t[0]] = t[1]
	}
	return in
}

func cluster(name, vpc string, public, private bool, cidrs ...string) ekstypes.Cluster {
	return ekstypes.Cluster{
		Name: aws.String(name), Version: aws.String("1.31"), Status: ekstypes.ClusterStatusActive,
		Endpoint:             aws.String("https://" + strings.ToUpper(name) + ".gr7.eu-west-1.eks.amazonaws.com"),
		CertificateAuthority: &ekstypes.Certificate{Data: aws.String(caData)},
		ResourcesVpcConfig:   &ekstypes.VpcConfigResponse{VpcId: aws.String(vpc), EndpointPublicAccess: public, EndpointPrivateAccess: private, PublicAccessCidrs: cidrs},
		AccessConfig:         &ekstypes.AccessConfigResponse{AuthenticationMode: ekstypes.AuthenticationModeApi},
	}
}

func testWorld() *world {
	return &world{
		clusters: map[string][]ekstypes.Cluster{
			"111111111111/eu-west-1": {
				cluster("payments", "vpc-a", false, true),
				cluster("web", "vpc-b", true, true, "0.0.0.0/0"),
			},
			"222222222222/us-east-1": {cluster("sandbox", "vpc-c", false, true)},
		},
		instances: map[string][]Instance{
			"111111111111/eu-west-1": {
				inst("i-0aaaaaaaaaaaaaaa1", "vpc-a", "running", tag("Name", "prod-bastion")),
				inst("i-0aaaaaaaaaaaaaaa2", "vpc-a", "running", tag("Name", "worker"), tag("eks:cluster-name", "payments")),
				inst("i-0aaaaaaaaaaaaaaa3", "vpc-a", "running", tag("Name", "tools")),
				inst("i-0aaaaaaaaaaaaaaa4", "vpc-z", "running", tag("Name", "jumpbox")),
			},
		},
		online:  map[string]bool{"i-0aaaaaaaaaaaaaaa1": true, "i-0aaaaaaaaaaaaaaa2": true, "i-0aaaaaaaaaaaaaaa3": true, "i-0aaaaaaaaaaaaaaa4": false},
		entries: map[string][]string{"payments": {"arn:aws:iam::111111111111:role/aws-reserved/sso.amazonaws.com/eu-west-1/AWSReservedSSO_ReadOnlyAccess_abc123"}},
	}
}

// ---- tests ----------------------------------------------------------------

func TestValidateSSO(t *testing.T) {
	if err := ValidateSSO(SSOConfig{StartURL: "https://acme.awsapps.com/start", Region: "eu-west-1"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []SSOConfig{
		{StartURL: "http://acme.awsapps.com/start", Region: "eu-west-1"},
		{StartURL: "https://acme.awsapps.com/start", Region: "Ireland"},
		{StartURL: "", Region: "eu-west-1"},
	} {
		if ValidateSSO(c) == nil {
			t.Errorf("ValidateSSO(%+v) = nil, want error", c)
		}
	}
}

func TestPickRole(t *testing.T) {
	if got := PickRole([]string{"AdministratorAccess", "ReadOnlyAccess"}, nil); got != "ReadOnlyAccess" {
		t.Errorf("got %s", got)
	}
	if got := PickRole([]string{"Zeta", "Alpha"}, nil); got != "Alpha" {
		t.Errorf("got %s", got)
	}
	if got := PickRole([]string{"view-only", "EKS_Admin"}, []string{"eksadmin"}); got != "EKS_Admin" {
		t.Errorf("got %s", got)
	}
}

func TestDeviceLoginCachesTokenInAWSCLIFormat(t *testing.T) {
	oidc := &fakeOIDC{pending: 2}
	a := &Auth{API: fakeFactory{oidc: oidc}, CacheFile: filepath.Join(t.TempDir(), "cache.json"), Sleep: func(context.Context, time.Duration) error { return nil }}
	c := SSOConfig{StartURL: "https://acme.awsapps.com/start", Region: "eu-west-1"}
	dev, err := a.Start(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if dev.UserCode != "ABCD-EFGH" || !strings.Contains(dev.VerificationURIComplete, "user_code") {
		t.Fatalf("device auth = %+v", dev)
	}
	tok, err := a.Wait(context.Background(), dev)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "access-1" {
		t.Fatalf("token = %+v", tok)
	}
	raw, _ := os.ReadFile(a.CacheFile)
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"startUrl", "region", "accessToken", "expiresAt", "clientId", "clientSecret", "registrationExpiresAt", "refreshToken"} {
		if m[k] == "" {
			t.Errorf("cache is missing %s", k)
		}
	}
	if ok, _ := a.Status(c); !ok {
		t.Error("Status = signed out after login")
	}
	if ok, _ := a.Status(SSOConfig{StartURL: "https://other.awsapps.com/start"}); ok {
		t.Error("a token for another portal must not count")
	}

	// An expired token is refreshed with the refresh token.
	a.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	tok, err = a.Token(context.Background(), c)
	if err != nil || tok.AccessToken != "access-2" || oidc.refreshed != 1 {
		t.Fatalf("refresh: tok=%+v err=%v refreshed=%d", tok, err, oidc.refreshed)
	}

	if err := a.Logout(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Token(context.Background(), c); err != ErrNotSignedIn {
		t.Fatalf("after logout err = %v", err)
	}
}

func TestTokenCachePathMatchesAWSCLI(t *testing.T) {
	p, err := TokenCachePath("kurix")
	if err != nil {
		t.Fatal(err)
	}
	// sha1("kurix"), as the AWS CLI names sso-session cache files.
	if filepath.Base(p) != "3971740c7fd8469ad97e2cd8107dd0fa8401b3b3.json" || !strings.HasSuffix(filepath.Dir(p), filepath.Join(".aws", "sso", "cache")) {
		t.Fatalf("path = %s", p)
	}
}

func TestListAccountsPagesAndPicksRoles(t *testing.T) {
	as, err := ListAccounts(context.Background(), fakeSSO{}, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if len(as) != 2 || as[0].Name != "dev" || as[1].Name != "prod" {
		t.Fatalf("accounts = %+v", as)
	}
	merged := MergeAccounts(as, []Account{{ID: "111111111111", Role: "AdministratorAccess", Skip: true}}, nil)
	if merged[0].Role != "ReadOnlyAccess" {
		t.Errorf("dev role = %s, want the read-only default", merged[0].Role)
	}
	if merged[1].Role != "AdministratorAccess" || !merged[1].Skip {
		t.Errorf("prod = %+v, want the saved choice kept", merged[1])
	}
}

func discover(t *testing.T, w *world) *Result {
	t.Helper()
	d := &Discoverer{API: fakeFactory{w: w}, SSO: SSOConfig{Region: "eu-west-1"}, Token: func(context.Context) (string, error) { return "tok", nil }}
	accounts := []Account{
		{ID: "111111111111", Name: "prod", Role: "ReadOnlyAccess"},
		{ID: "222222222222", Name: "dev", Role: "ReadOnlyAccess"},
		{ID: "333333333333", Name: "skipped", Role: "ReadOnlyAccess", Skip: true},
	}
	var last Progress
	d.Progress = func(p Progress) { last = p }
	res, err := d.Run(context.Background(), accounts)
	if err != nil {
		t.Fatal(err)
	}
	if last.Phase != "done" || last.AccountsDone != 2 || last.AccountsWithEKS != 2 || last.ClustersFound != 3 {
		t.Errorf("progress = %+v", last)
	}
	return res
}

func TestDiscoverFindsClustersAndBastions(t *testing.T) {
	res := discover(t, testWorld())
	if res.AccountsScanned != 2 || len(res.Clusters) != 3 {
		t.Fatalf("scanned %d accounts, %d clusters", res.AccountsScanned, len(res.Clusters))
	}
	by := map[string]Cluster{}
	for _, c := range res.Clusters {
		by[c.Name] = c
	}

	pay := by["payments"]
	if pay.ID != "111111111111/eu-west-1/payments" || pay.Recommended != AccessSSM {
		t.Fatalf("payments = %+v", pay)
	}
	if len(pay.Bastions) == 0 || pay.Bastions[0].ID != "i-0aaaaaaaaaaaaaaa1" {
		t.Fatalf("payments bastions = %+v", pay.Bastions)
	}
	for _, b := range pay.Bastions {
		if b.ID == "i-0aaaaaaaaaaaaaaa2" {
			t.Error("a worker node must not be offered as a bastion")
		}
	}
	if pay.AccessEntry != "found" {
		t.Errorf("access entry = %s", pay.AccessEntry)
	}

	if web := by["web"]; web.Recommended != AccessDirect || len(web.Bastions) != 0 {
		t.Errorf("web = %+v", web)
	}

	sb := by["sandbox"]
	if sb.Recommended != AccessUnreachable || sb.AccessEntry != "missing" || len(sb.Notes) == 0 {
		t.Errorf("sandbox = %+v", sb)
	}
}

func TestRankBastionsPrefersExplicitTag(t *testing.T) {
	all := []instance{
		{id: "i-1", name: "prod-bastion", state: "running", vpc: "vpc-a", ssm: "Online", tags: map[string]string{"Name": "prod-bastion"}},
		{id: "i-2", name: "tunnel", state: "running", vpc: "vpc-a", ssm: "Online", tags: map[string]string{"Name": "tunnel", "kurix:bastion": "true"}},
		{id: "i-3", name: "db", state: "running", vpc: "vpc-x", ssm: "Online", tags: map[string]string{"Name": "db"}},
	}
	got := rankBastions(all, Cluster{VpcID: "vpc-a"})
	if len(got) != 2 || got[0].ID != "i-2" || got[1].ID != "i-1" {
		t.Fatalf("ranking = %+v", got)
	}
}

func TestConfigureWritesKubeconfigAndAWSConfig(t *testing.T) {
	res := discover(t, testWorld())
	p := PathsIn(t.TempDir())
	st := &State{SSO: SSOConfig{StartURL: "https://acme.awsapps.com/start", Region: "eu-west-1"}, Clusters: res.Clusters,
		Accounts: []Account{{ID: "111111111111", Name: "prod", Role: "ReadOnlyAccess"}}}

	var payID, webID, sbID string
	for _, c := range st.Clusters {
		switch c.Name {
		case "payments":
			payID = c.ID
		case "web":
			webID = c.ID
		case "sandbox":
			sbID = c.ID
		}
	}
	if _, err := Configure(p, st, []Selection{{ID: sbID}}, Tools{}); err == nil {
		t.Fatal("an unreachable cluster must not be configured without a bastion")
	}
	out, err := Configure(p, st, []Selection{{ID: payID}, {ID: webID}}, Tools{AWS: "/usr/bin/aws"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].Context != "prod/eu-west-1/payments" || out[0].Port != FirstTunnelPort || out[0].Bastion != "i-0aaaaaaaaaaaaaaa1" {
		t.Fatalf("configured = %+v", out)
	}

	kc, err := clientcmd.LoadFromFile(p.Kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	pay := kc.Clusters["prod/eu-west-1/payments"]
	if pay.Server != "https://127.0.0.1:16443" || pay.TLSServerName != "PAYMENTS.gr7.eu-west-1.eks.amazonaws.com" {
		t.Errorf("payments cluster = %s / %s", pay.Server, pay.TLSServerName)
	}
	if web := kc.Clusters["prod/eu-west-1/web"]; web.Server != "https://WEB.gr7.eu-west-1.eks.amazonaws.com" || web.TLSServerName != "" {
		t.Errorf("web cluster = %+v", web)
	}
	ex := kc.AuthInfos["prod/eu-west-1/payments"].Exec
	if ex.Command != "/usr/bin/aws" || strings.Join(ex.Args, " ") != "eks get-token --cluster-name payments --region eu-west-1 --output json" {
		t.Errorf("exec = %s %v", ex.Command, ex.Args)
	}
	env := map[string]string{}
	for _, e := range ex.Env {
		env[e.Name] = e.Value
	}
	if env["AWS_CONFIG_FILE"] != p.AWSConfig || env["AWS_PROFILE"] != "kurix-111111111111-ReadOnlyAccess" {
		t.Errorf("exec env = %v", env)
	}
	if kc.CurrentContext != "prod/eu-west-1/payments" {
		t.Errorf("current-context = %s", kc.CurrentContext)
	}

	cfg, _ := os.ReadFile(p.AWSConfig)
	for _, want := range []string{"[sso-session kurix]", "sso_start_url = https://acme.awsapps.com/start", "[profile kurix-111111111111-ReadOnlyAccess]", "sso_account_id = 111111111111"} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("AWS config is missing %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(string(cfg), "aws_secret_access_key") || strings.Contains(string(cfg), "accessToken") {
		t.Error("AWS config must not hold secrets")
	}

	// The state remembers the configuration, and a later discovery keeps it.
	saved, err := LoadState(p)
	if err != nil {
		t.Fatal(err)
	}
	c := saved.ClusterByContext("prod/eu-west-1/payments")
	if c == nil || c.Access != AccessSSM || c.LocalPort != FirstTunnelPort {
		t.Fatalf("saved = %+v", c)
	}
	merged := MergeClusters(discover(t, testWorld()).Clusters, saved.Clusters)
	n := 0
	for _, m := range merged {
		if m.Configured {
			n++
		}
	}
	if n != 2 {
		t.Errorf("configured after rediscovery = %d, want 2", n)
	}

	// A bastion picked by hand, and a second private cluster gets the next port.
	out, err = Configure(p, saved, []Selection{{ID: sbID, Access: AccessSSM, Bastion: "i-0bbbbbbbbbbbbbbb1"}}, Tools{})
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Port != FirstTunnelPort+1 {
		t.Errorf("port = %d", out[0].Port)
	}
	if _, err := Configure(p, saved, []Selection{{ID: sbID, Access: AccessSSM, Bastion: "not-an-id; rm -rf"}}, Tools{}); err == nil {
		t.Error("a bad instance ID must be refused")
	}
}

func TestTunnelArgsAndEnv(t *testing.T) {
	c := Cluster{Context: "prod/eu-west-1/payments", AccountID: "111111111111", Role: "ReadOnlyAccess", Region: "eu-west-1",
		Endpoint: "https://ABC.gr7.eu-west-1.eks.amazonaws.com", Access: AccessSSM, Bastion: "i-0aaaaaaaaaaaaaaa1", LocalPort: 16443}
	got := strings.Join(TunnelArgs(c), " ")
	want := "ssm start-session --target i-0aaaaaaaaaaaaaaa1 --document-name AWS-StartPortForwardingSessionToRemoteHost --parameters host=ABC.gr7.eu-west-1.eks.amazonaws.com,portNumber=443,localPortNumber=16443 --region eu-west-1"
	if got != want {
		t.Errorf("args = %s", got)
	}
	env := AWSEnv([]string{"AWS_ACCESS_KEY_ID=leak", "AWS_PROFILE=mine", "HOME=/h", "PATH=/bin"}, PathsIn("/k"), c)
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "leak") || strings.Contains(joined, "AWS_PROFILE=mine") {
		t.Errorf("shell credentials leaked into the tunnel env:\n%s", joined)
	}
	if !strings.Contains(joined, "AWS_PROFILE=kurix-111111111111-ReadOnlyAccess") || !strings.Contains(joined, "HOME=/h") {
		t.Errorf("env = %s", joined)
	}
}
