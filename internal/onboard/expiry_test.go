package onboard

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
)

// signedIn returns an Auth with a fresh sign-in cached and a clock to move.
func signedIn(t *testing.T, oidc *fakeOIDC) (*Auth, SSOConfig, *time.Time) {
	t.Helper()
	now := time.Now()
	a := &Auth{API: fakeFactory{oidc: oidc}, CacheFile: filepath.Join(t.TempDir(), "cache.json"),
		Sleep: func(context.Context, time.Duration) error { return nil }, Now: func() time.Time { return now }}
	c := SSOConfig{StartURL: "https://acme.awsapps.com/start", Region: "eu-west-1"}
	dev, err := a.Start(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Wait(context.Background(), dev); err != nil {
		t.Fatal(err)
	}
	return a, c, &now
}

func TestCheckReportsValidThenRenewable(t *testing.T) {
	a, c, now := signedIn(t, &fakeOIDC{})
	if s := a.Check(c); s.State != SSOValid || !s.Renews {
		t.Fatalf("fresh sign-in: %+v", s)
	}
	*now = now.Add(2 * time.Hour)
	if s := a.Check(c); s.State != SSORenewable || !s.Usable() {
		t.Fatalf("access token ran out, refresh token there: %+v", s)
	}
	if s := a.Check(SSOConfig{StartURL: "https://other.awsapps.com/start"}); s.State != SSONone {
		t.Fatalf("other portal: %+v", s)
	}
}

// The bug from the field: the access token had expired overnight, the SSO
// session had ended so AWS refused the refresh, yet the page said "signed
// in" because a refresh token was cached.
func TestRefusedRefreshShowsExpired(t *testing.T) {
	oidc := &fakeOIDC{refreshErr: &oidctypes.InvalidGrantException{Message: ptr("session ended")}}
	a, c, now := signedIn(t, oidc)
	*now = now.Add(11 * time.Hour)
	_, err := a.Token(context.Background(), c)
	if !errors.Is(err, ErrSessionExpired) || !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err = %v, want ErrSessionExpired (which is also ErrNotSignedIn)", err)
	}
	s := a.Check(c)
	if s.State != SSOExpired || s.Usable() {
		t.Fatalf("after a refused refresh: %+v", s)
	}
	if ok, _ := a.Status(c); ok {
		t.Fatal("Status still says signed in")
	}
	// No second call to AWS for a refresh token it already refused.
	if _, err := a.Token(context.Background(), c); !errors.Is(err, ErrSessionExpired) || oidc.refreshed != 1 {
		t.Fatalf("err=%v refreshed=%d", err, oidc.refreshed)
	}

	// Signing in again clears it.
	oidc.refreshErr = nil
	dev, err := a.Start(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	*now = time.Now()
	if _, err := a.Wait(context.Background(), dev); err != nil {
		t.Fatal(err)
	}
	if s := a.Check(c); s.State != SSOValid {
		t.Fatalf("after signing in again: %+v", s)
	}
}

func TestUnreachableAWSDoesNotExpireTheSignIn(t *testing.T) {
	oidc := &fakeOIDC{refreshErr: errors.New("dial tcp: i/o timeout")}
	a, c, now := signedIn(t, oidc)
	*now = now.Add(2 * time.Hour)
	_, err := a.Token(context.Background(), c)
	if err == nil || errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err = %v, want a network error", err)
	}
	if s := a.Check(c); s.State != SSORenewable {
		t.Fatalf("a network failure must not mark the sign-in expired: %+v", s)
	}
}

func TestExpiredWithoutRefreshToken(t *testing.T) {
	a, c, now := signedIn(t, &fakeOIDC{})
	tok, _ := a.load()
	tok.RefreshToken = ""
	if err := a.save(tok); err != nil {
		t.Fatal(err)
	}
	if s := a.Check(c); s.State != SSOValid || s.Renews {
		t.Fatalf("%+v", s)
	}
	*now = now.Add(time.Hour)
	if s := a.Check(c); s.State != SSOExpired {
		t.Fatalf("%+v", s)
	}
	if _, err := a.Token(context.Background(), c); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("err = %v", err)
	}
}

func TestRejectMarksTheSignInExpired(t *testing.T) {
	a, c, _ := signedIn(t, &fakeOIDC{})
	a.Reject()
	if s := a.Check(c); s.State != SSOExpired {
		t.Fatalf("%+v", s)
	}
}

func ptr(s string) *string { return &s }
