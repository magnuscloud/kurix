package setupapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"

	"github.com/magnuscloud/kurix/internal/connect"
	"github.com/magnuscloud/kurix/internal/kube"
	"github.com/magnuscloud/kurix/internal/onboard"
)

type fakeOIDC struct{}

func (fakeOIDC) RegisterClient(context.Context, *ssooidc.RegisterClientInput, ...func(*ssooidc.Options)) (*ssooidc.RegisterClientOutput, error) {
	return &ssooidc.RegisterClientOutput{ClientId: aws.String("c"), ClientSecret: aws.String("s"), ClientSecretExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
}
func (fakeOIDC) StartDeviceAuthorization(context.Context, *ssooidc.StartDeviceAuthorizationInput, ...func(*ssooidc.Options)) (*ssooidc.StartDeviceAuthorizationOutput, error) {
	return &ssooidc.StartDeviceAuthorizationOutput{DeviceCode: aws.String("d"), UserCode: aws.String("WXYZ-1234"), ExpiresIn: 600, Interval: 1,
		VerificationUri: aws.String("https://device.example/"), VerificationUriComplete: aws.String("https://device.example/?user_code=WXYZ-1234")}, nil
}
func (fakeOIDC) CreateToken(context.Context, *ssooidc.CreateTokenInput, ...func(*ssooidc.Options)) (*ssooidc.CreateTokenOutput, error) {
	return &ssooidc.CreateTokenOutput{AccessToken: aws.String("tok"), ExpiresIn: 3600}, nil
}

type factory struct{ onboard.SDK }

func (factory) OIDC(string) onboard.OIDCAPI   { return fakeOIDC{} }
func (factory) STS(aws.Config) onboard.STSAPI { return fakeSTS{} }

type fakeSTS struct{}

func (fakeSTS) GetCallerIdentity(context.Context) (onboard.Identity, error) {
	return onboard.Identity{Account: "570000000000", Arn: "arn:aws:iam::570000000000:root"}, nil
}

func newService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	paths := onboard.PathsIn(dir)
	t.Setenv("KUBECONFIG", filepath.Join(dir, "none")) // never the real ~/.kube/config
	mgr := connect.New(kube.Options{}, paths, nil)
	s := &Service{Paths: paths, API: factory{}, Conn: mgr, BaseCtx: context.Background(),
		Auth:  &onboard.Auth{API: factory{}, CacheFile: filepath.Join(dir, "token.json"), Sleep: func(context.Context, time.Duration) error { return nil }},
		Tools: func(context.Context) []onboard.Tool { return []onboard.Tool{{Name: "AWS CLI v2", OK: true}} },
		Look:  func(string) string { return "aws" },
		login: loginJob{State: "idle"}, discovery: discoveryJob{State: "idle"}}
	s.Log = slog.Default()
	return s
}

func request(h http.Handler, method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = "127.0.0.1:9100"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var jsonHdr = map[string]string{"X-Kurix-Request": "1", "Content-Type": "application/json"}

func TestLocalOnly(t *testing.T) {
	h := newService(t).Handler()

	req := httptest.NewRequest(http.MethodGet, Prefix+"aws/status", nil)
	req.Host = "evil.example:9100" // DNS rebinding
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("foreign Host = %d", rec.Code)
	}

	if rec := request(h, http.MethodPost, Prefix+"aws/logout", "{}", map[string]string{"Content-Type": "application/json"}); rec.Code != http.StatusForbidden {
		t.Errorf("POST without X-Kurix-Request = %d", rec.Code)
	}
	if rec := request(h, http.MethodPost, Prefix+"aws/logout", "{}", map[string]string{"X-Kurix-Request": "1", "Content-Type": "text/plain"}); rec.Code != http.StatusForbidden {
		t.Errorf("POST with a form content type = %d", rec.Code)
	}
	hdr := map[string]string{"X-Kurix-Request": "1", "Content-Type": "application/json", "Origin": "https://evil.example"}
	if rec := request(h, http.MethodPost, Prefix+"aws/logout", "{}", hdr); rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin POST = %d", rec.Code)
	}
	if rec := request(h, http.MethodPost, Prefix+"aws/logout", "{}", jsonHdr); rec.Code != http.StatusOK {
		t.Errorf("local POST = %d %s", rec.Code, rec.Body)
	}
	for _, host := range []string{"localhost:9100", "[::1]:9100", "127.0.0.1"} {
		if !loopbackHost(host) {
			t.Errorf("loopbackHost(%s) = false", host)
		}
	}
}

func TestLoginFlowAndStatus(t *testing.T) {
	s := newService(t)
	h := s.Handler()

	rec := request(h, http.MethodPost, Prefix+"aws/login", `{"startUrl":"ftp://x","region":"eu-west-1"}`, jsonHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad start URL = %d", rec.Code)
	}
	rec = request(h, http.MethodPost, Prefix+"aws/login", `{"startUrl":"https://acme.awsapps.com/start","region":"eu-west-1"}`, jsonHdr)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "WXYZ-1234") {
		t.Fatalf("login = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), `"d"`) || strings.Contains(rec.Body.String(), "deviceCode") {
		t.Error("the device code must not be sent to the browser")
	}

	var st Status
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec = request(h, http.MethodGet, Prefix+"aws/status", "", nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if st.Login.State == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.Login.State != "done" || !st.SignedIn || st.SSO.Region != "eu-west-1" || len(st.Tools) != 1 {
		t.Fatalf("status = %+v", st)
	}
	if strings.Contains(rec.Body.String(), `"tok"`) {
		t.Error("the access token must not be sent to the browser")
	}
}

func TestConfigureNeedsDiscovery(t *testing.T) {
	h := newService(t).Handler()
	rec := request(h, http.MethodPost, Prefix+"aws/configure", `{"clusters":[{"id":"1/eu-west-1/x"}]}`, jsonHdr)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("configure before sign-in = %d %s", rec.Code, rec.Body)
	}
	rec = request(h, http.MethodPost, Prefix+"aws/configure", `{"clusters":[],"extra":1}`, jsonHdr)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown field = %d", rec.Code)
	}
}

func TestContextsWithoutKubeconfig(t *testing.T) {
	h := newService(t).Handler()
	rec := request(h, http.MethodGet, Prefix+"contexts", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"contexts":[]`) {
		t.Errorf("contexts = %d %s", rec.Code, rec.Body)
	}
	rec = request(h, http.MethodPost, Prefix+"connect", `{"context":"nope"}`, jsonHdr)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("connect to a missing context = %d %s", rec.Code, rec.Body)
	}
}

func TestPasteSTSAddsAccountWithoutSSO(t *testing.T) {
	s := newService(t)
	h := s.Handler()
	body := `{"credentials":"$Env:AWS_ACCESS_KEY_ID=\"ASIAABCDEFGHIJKLMNOP\"\n$Env:AWS_SECRET_ACCESS_KEY=\"sec\"\n$Env:AWS_SESSION_TOKEN=\"tok\"","name":"sandbox"}`
	if rec := request(h, http.MethodPost, Prefix+"aws/sts", body, jsonHdr); rec.Code != http.StatusOK {
		t.Fatalf("paste = %d %s", rec.Code, rec.Body)
	}
	rec := request(h, http.MethodGet, Prefix+"aws/status?tools=0", "", nil)
	if !strings.Contains(rec.Body.String(), `"accountId":"570000000000"`) || strings.Contains(rec.Body.String(), "ASIAABCDEFGHIJKLMNOP") {
		t.Errorf("status = %s", rec.Body)
	}
	rec = request(h, http.MethodGet, Prefix+"aws/accounts", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auth":"sts"`) {
		t.Errorf("accounts = %d %s", rec.Code, rec.Body)
	}
	if rec := request(h, http.MethodPost, Prefix+"aws/sts", `{"credentials":"nothing"}`, jsonHdr); rec.Code != http.StatusBadRequest {
		t.Errorf("bad paste = %d", rec.Code)
	}
	if rec := request(h, http.MethodPost, Prefix+"aws/sts/forget", `{"accountId":"570000000000"}`, jsonHdr); rec.Code != http.StatusOK {
		t.Errorf("forget = %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(s.Paths.AWSCredentials); !os.IsNotExist(err) {
		t.Error("credentials file should be removed")
	}
}

type refusingOIDC struct{ fakeOIDC }

func (refusingOIDC) CreateToken(context.Context, *ssooidc.CreateTokenInput, ...func(*ssooidc.Options)) (*ssooidc.CreateTokenOutput, error) {
	return nil, &oidctypes.InvalidGrantException{Message: aws.String("session ended")}
}

type refusingFactory struct{ factory }

func (refusingFactory) OIDC(string) onboard.OIDCAPI { return refusingOIDC{} }

// An SSO token that ran out overnight, with a refresh token AWS no longer
// accepts, must show as expired, not as signed in.
func TestStatusShowsExpiredSSOSignIn(t *testing.T) {
	s := newService(t)
	s.Auth.API = refusingFactory{}
	cfg := onboard.SSOConfig{StartURL: "https://acme.awsapps.com/start", Region: "eu-central-1"}
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		t.Fatal(err)
	}
	st.SSO = cfg
	st.ScannedAt = time.Now().Add(-12 * time.Hour)
	if err := onboard.SaveState(s.Paths, st); err != nil {
		t.Fatal(err)
	}
	tok := onboard.CachedToken{StartURL: cfg.StartURL, Region: cfg.Region, AccessToken: "old",
		ExpiresAt: time.Now().Add(-11 * time.Hour).UTC().Format(time.RFC3339),
		ClientID:  "c", ClientSecret: "s", RefreshToken: "r",
		RegistrationExpiresAt: time.Now().Add(80 * 24 * time.Hour).UTC().Format(time.RFC3339)}
	b, _ := json.Marshal(tok)
	if err := os.WriteFile(s.Auth.CacheFile, b, 0o600); err != nil {
		t.Fatal(err)
	}

	rec := request(s.Handler(), http.MethodGet, Prefix+"aws/status?tools=0", "", nil)
	var got Status
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err, rec.Body.String())
	}
	if got.SignedIn || got.SSOState != onboard.SSOExpired || got.ExpiresAt == nil {
		t.Fatalf("status = signedIn %v state %s expires %v", got.SignedIn, got.SSOState, got.ExpiresAt)
	}

	// Listing accounts again says why, with a code the UI understands.
	rec = request(s.Handler(), http.MethodGet, Prefix+"aws/accounts?refresh=1", "", nil)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "session_expired") {
		t.Fatalf("accounts = %d %s", rec.Code, rec.Body)
	}
}
