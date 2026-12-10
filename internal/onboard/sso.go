package onboard

import (
	"context"
	"crypto/sha1" //nolint:gosec // the AWS CLI names its SSO cache files by SHA-1; not used for security
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssooidc"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
)

// ErrNotSignedIn means there is no usable SSO token: sign in first.
var ErrNotSignedIn = errors.New("not signed in to AWS (use Connect AWS in the UI, or run `kurix aws login` or `kurix aws sts`)")

// ErrSessionExpired means there was an SSO sign-in, but it has run out (or
// AWS no longer accepts it) and cannot be renewed. errors.Is(err,
// ErrNotSignedIn) is also true for it.
var ErrSessionExpired error = sessionExpired{}

type sessionExpired struct{}

func (sessionExpired) Error() string {
	return "your AWS SSO sign-in has expired: sign in again (Sign in again in Connect AWS, or run `kurix aws login`)"
}

func (sessionExpired) Is(target error) bool { return target == ErrNotSignedIn }

var regionRE = regexp.MustCompile(`^[a-z]{2}(-gov|-iso[a-z]*)?-[a-z]+-\d$`)

// ValidateSSO checks the start URL and region a user typed.
func ValidateSSO(c SSOConfig) error {
	u, err := url.Parse(strings.TrimSpace(c.StartURL))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("the SSO start URL must be an https URL, such as https://my-org.awsapps.com/start")
	}
	if !regionRE.MatchString(c.Region) {
		return fmt.Errorf("%q is not an AWS region (the region where IAM Identity Center runs, such as eu-west-1)", c.Region)
	}
	return nil
}

// CachedToken is the AWS CLI's SSO token cache format, so the AWS CLI and
// Kurix share one sign-in. It is a secret: it stays in the user's home
// folder (mode 0600) and is never written anywhere else.
type CachedToken struct {
	StartURL              string `json:"startUrl"`
	Region                string `json:"region"`
	AccessToken           string `json:"accessToken"`
	ExpiresAt             string `json:"expiresAt"`
	ClientID              string `json:"clientId,omitempty"`
	ClientSecret          string `json:"clientSecret,omitempty"`
	RegistrationExpiresAt string `json:"registrationExpiresAt,omitempty"`
	RefreshToken          string `json:"refreshToken,omitempty"`
}

const timeFormat = "2006-01-02T15:04:05Z"

func (t *CachedToken) expiry() time.Time {
	e, err := time.Parse(time.RFC3339, t.ExpiresAt)
	if err != nil {
		return time.Time{}
	}
	return e
}

func (t *CachedToken) registrationExpiry() time.Time {
	e, err := time.Parse(time.RFC3339, t.RegistrationExpiresAt)
	if err != nil {
		return time.Time{}
	}
	return e
}

// TokenCachePath is where the AWS CLI keeps the token for an sso-session:
// ~/.aws/sso/cache/<sha1(session name)>.json.
func TokenCachePath(session string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	sum := sha1.Sum([]byte(session)) //nolint:gosec
	return filepath.Join(home, ".aws", "sso", "cache", hex.EncodeToString(sum[:])+".json"), nil
}

// DeviceAuth is a sign-in in progress: the user opens VerificationURIComplete
// (or VerificationURI and types UserCode) and approves.
type DeviceAuth struct {
	UserCode                string    `json:"userCode"`
	VerificationURI         string    `json:"verificationUri"`
	VerificationURIComplete string    `json:"verificationUriComplete"`
	ExpiresAt               time.Time `json:"expiresAt"`

	sso          SSOConfig
	deviceCode   string
	clientID     string
	clientSecret string
	regExpiresAt time.Time
	interval     time.Duration
}

// Auth signs in to IAM Identity Center and keeps the token fresh.
type Auth struct {
	API       Factory
	CacheFile string // TokenCachePath(SessionName) by default
	Now       func() time.Time
	Sleep     func(context.Context, time.Duration) error

	mu   sync.Mutex
	dead map[string]bool // tokens AWS refused to renew or accept, by fingerprint
}

// SSOState says how usable the cached SSO sign-in is.
type SSOState string

const (
	// SSONone: no sign-in for this portal (never signed in, or signed out).
	SSONone SSOState = "none"
	// SSOValid: the access token is good for at least two more minutes.
	SSOValid SSOState = "valid"
	// SSORenewable: the access token has run out (or nearly), but there is
	// a refresh token that has not been tried yet.
	SSORenewable SSOState = "renewable"
	// SSOExpired: the sign-in ran out and cannot be renewed: sign in again.
	SSOExpired SSOState = "expired"
)

// SSOStatus is the state of the cached sign-in, read without any AWS call.
type SSOStatus struct {
	State     SSOState  `json:"state"`
	ExpiresAt time.Time `json:"expiresAt"`
	// Renews is true when Kurix can renew the access token by itself (until
	// the user's IAM Identity Center session ends, which AWS does not say).
	Renews bool `json:"renews"`
}

// Usable reports whether the sign-in can be used (perhaps after a renewal).
func (s SSOStatus) Usable() bool { return s.State == SSOValid || s.State == SSORenewable }

func fingerprint(t *CachedToken) string {
	sum := sha256.Sum256([]byte(t.AccessToken + "\x00" + t.RefreshToken + "\x00" + t.ExpiresAt))
	return hex.EncodeToString(sum[:8])
}

func (a *Auth) isDead(t *CachedToken) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dead[fingerprint(t)]
}

func (a *Auth) markDead(t *CachedToken) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dead == nil {
		a.dead = map[string]bool{}
	}
	a.dead[fingerprint(t)] = true
}

// Reject records that AWS refused the cached sign-in (for example
// UnauthorizedException after the SSO session ended or was revoked), so it
// shows as expired until the user signs in again.
func (a *Auth) Reject() {
	if t, err := a.load(); err == nil {
		a.markDead(t)
	}
}

// NewAuth returns an Auth that uses the AWS CLI's token cache.
func NewAuth(api Factory) (*Auth, error) {
	p, err := TokenCachePath(SessionName)
	if err != nil {
		return nil, err
	}
	return &Auth{API: api, CacheFile: p}, nil
}

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Auth) sleep(ctx context.Context, d time.Duration) error {
	if a.Sleep != nil {
		return a.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Start begins a device sign-in.
func (a *Auth) Start(ctx context.Context, c SSOConfig) (*DeviceAuth, error) {
	if err := ValidateSSO(c); err != nil {
		return nil, err
	}
	oidc := a.API.OIDC(c.Region)
	reg, err := oidc.RegisterClient(ctx, &ssooidc.RegisterClientInput{
		ClientName: aws.String("kurix"),
		ClientType: aws.String("public"),
		Scopes:     []string{"sso:account:access"},
	})
	if err != nil {
		return nil, fmt.Errorf("registering with IAM Identity Center in %s: %s", c.Region, errText(err))
	}
	dev, err := oidc.StartDeviceAuthorization(ctx, &ssooidc.StartDeviceAuthorizationInput{
		ClientId: reg.ClientId, ClientSecret: reg.ClientSecret, StartUrl: aws.String(c.StartURL),
	})
	if err != nil {
		return nil, fmt.Errorf("starting sign-in (check the start URL and that %s is the Identity Center region): %s", c.Region, errText(err))
	}
	interval := time.Duration(dev.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &DeviceAuth{
		UserCode:                aws.ToString(dev.UserCode),
		VerificationURI:         aws.ToString(dev.VerificationUri),
		VerificationURIComplete: aws.ToString(dev.VerificationUriComplete),
		ExpiresAt:               a.now().Add(time.Duration(dev.ExpiresIn) * time.Second),
		sso:                     c,
		deviceCode:              aws.ToString(dev.DeviceCode),
		clientID:                aws.ToString(reg.ClientId),
		clientSecret:            aws.ToString(reg.ClientSecret),
		regExpiresAt:            time.Unix(reg.ClientSecretExpiresAt, 0).UTC(),
		interval:                interval,
	}, nil
}

// Wait polls until the user approves the sign-in, then caches the token.
func (a *Auth) Wait(ctx context.Context, d *DeviceAuth) (*CachedToken, error) {
	oidc := a.API.OIDC(d.sso.Region)
	interval := d.interval
	for {
		if a.now().After(d.ExpiresAt) {
			return nil, errors.New("the sign-in code expired before it was approved; start again")
		}
		out, err := oidc.CreateToken(ctx, &ssooidc.CreateTokenInput{
			ClientId:     aws.String(d.clientID),
			ClientSecret: aws.String(d.clientSecret),
			GrantType:    aws.String("urn:ietf:params:oauth:grant-type:device_code"),
			DeviceCode:   aws.String(d.deviceCode),
		})
		if err == nil {
			t := &CachedToken{
				StartURL:              d.sso.StartURL,
				Region:                d.sso.Region,
				AccessToken:           aws.ToString(out.AccessToken),
				ExpiresAt:             a.now().Add(time.Duration(out.ExpiresIn) * time.Second).UTC().Format(timeFormat),
				ClientID:              d.clientID,
				ClientSecret:          d.clientSecret,
				RegistrationExpiresAt: d.regExpiresAt.Format(timeFormat),
				RefreshToken:          aws.ToString(out.RefreshToken),
			}
			if err := a.save(t); err != nil {
				return nil, fmt.Errorf("saving the SSO token: %w", err)
			}
			return t, nil
		}
		var pending *oidctypes.AuthorizationPendingException
		var slow *oidctypes.SlowDownException
		switch {
		case errors.As(err, &pending):
		case errors.As(err, &slow):
			interval += 5 * time.Second
		default:
			var denied *oidctypes.AccessDeniedException
			if errors.As(err, &denied) {
				return nil, errors.New("the sign-in was denied in the browser")
			}
			return nil, fmt.Errorf("finishing sign-in: %s", errText(err))
		}
		if err := a.sleep(ctx, interval); err != nil {
			return nil, err
		}
	}
}

func (a *Auth) load() (*CachedToken, error) {
	b, err := os.ReadFile(a.CacheFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotSignedIn
	}
	if err != nil {
		return nil, err
	}
	var t CachedToken
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, ErrNotSignedIn
	}
	return &t, nil
}

func (a *Auth) save(t *CachedToken) error {
	a.mu.Lock()
	delete(a.dead, fingerprint(t)) // a new sign-in or renewal is good again
	a.mu.Unlock()
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return writeFileAtomic(a.CacheFile, b)
}

// Token returns a valid access token for the given portal, refreshing it
// when it is about to expire and a refresh token is available.
func (a *Auth) Token(ctx context.Context, c SSOConfig) (*CachedToken, error) {
	t, err := a.load()
	if err != nil {
		return nil, err
	}
	if c.StartURL != "" && !strings.EqualFold(strings.TrimRight(t.StartURL, "/#"), strings.TrimRight(c.StartURL, "/#")) {
		return nil, ErrNotSignedIn
	}
	if a.isDead(t) {
		return nil, ErrSessionExpired
	}
	if a.now().Add(2 * time.Minute).Before(t.expiry()) {
		return t, nil
	}
	if !a.renews(t) {
		return nil, ErrSessionExpired
	}
	out, err := a.API.OIDC(t.Region).CreateToken(ctx, &ssooidc.CreateTokenInput{
		ClientId:     aws.String(t.ClientID),
		ClientSecret: aws.String(t.ClientSecret),
		GrantType:    aws.String("refresh_token"),
		RefreshToken: aws.String(t.RefreshToken),
	})
	if err != nil {
		if errCode(err) == "" {
			// No answer from AWS (network, proxy, timeout): the sign-in may
			// still be good, so do not call it expired.
			return nil, fmt.Errorf("could not reach AWS IAM Identity Center in %s to renew the sign-in: %s", t.Region, errText(err))
		}
		// AWS answered and refused (the session ended, was revoked, or the
		// refresh token expired).
		a.markDead(t)
		return nil, ErrSessionExpired
	}
	t.AccessToken = aws.ToString(out.AccessToken)
	t.ExpiresAt = a.now().Add(time.Duration(out.ExpiresIn) * time.Second).UTC().Format(timeFormat)
	if rt := aws.ToString(out.RefreshToken); rt != "" {
		t.RefreshToken = rt
	}
	if err := a.save(t); err != nil {
		return nil, err
	}
	return t, nil
}

func (a *Auth) renews(t *CachedToken) bool {
	return t.RefreshToken != "" && t.ClientID != "" && a.now().Before(t.registrationExpiry())
}

// Check reports the state of the cached sign-in for the portal, without
// calling AWS.
func (a *Auth) Check(c SSOConfig) SSOStatus {
	t, err := a.load()
	if err != nil {
		return SSOStatus{State: SSONone}
	}
	if c.StartURL != "" && !strings.EqualFold(strings.TrimRight(t.StartURL, "/#"), strings.TrimRight(c.StartURL, "/#")) {
		return SSOStatus{State: SSONone}
	}
	out := SSOStatus{ExpiresAt: t.expiry(), Renews: a.renews(t)}
	switch {
	case a.isDead(t):
		out.State, out.Renews = SSOExpired, false
	case a.now().Add(2 * time.Minute).Before(out.ExpiresAt):
		out.State = SSOValid
	case out.Renews:
		out.State = SSORenewable
	default:
		out.State = SSOExpired
	}
	return out
}

// Status reports whether a usable token is cached, without refreshing it.
func (a *Auth) Status(c SSOConfig) (signedIn bool, expiresAt time.Time) {
	s := a.Check(c)
	return s.Usable(), s.ExpiresAt
}

// Logout removes the cached token.
func (a *Auth) Logout() error {
	err := os.Remove(a.CacheFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// TokenFunc adapts Token for credential providers.
func (a *Auth) TokenFunc(c SSOConfig) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		t, err := a.Token(ctx, c)
		if err != nil {
			return "", err
		}
		return t.AccessToken, nil
	}
}
