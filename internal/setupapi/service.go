// Package setupapi serves the onboarding flow to the web UI: AWS SSO
// sign-in, account and role selection, EKS and bastion discovery, and
// writing kubeconfig contexts, plus switching the connected context.
//
// It is only mounted when Kurix serves on a loopback address (the
// launcher's `node kurix.cjs ui`), and every request must come from that
// address: these endpoints change local files, never a cluster.
package setupapi

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/magnuscloud/kurix/internal/connect"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// Service holds onboarding state between requests.
type Service struct {
	Paths   onboard.Paths
	API     onboard.Factory
	Auth    *onboard.Auth
	Conn    *connect.Manager
	Log     *slog.Logger
	Tools   func(context.Context) []onboard.Tool
	Look    func(string) string
	BaseCtx context.Context

	mu        sync.Mutex // guards state file writes and the jobs below
	login     loginJob
	discovery discoveryJob
}

type loginJob struct {
	State  string              `json:"state"` // idle, pending, done, error
	Device *onboard.DeviceAuth `json:"device,omitempty"`
	Error  string              `json:"error,omitempty"`
	cancel context.CancelFunc
}

type discoveryJob struct {
	State      string           `json:"state"` // idle, running, done, error
	Progress   onboard.Progress `json:"progress"`
	Error      string           `json:"error,omitempty"`
	StartedAt  time.Time        `json:"startedAt,omitzero"`
	FinishedAt time.Time        `json:"finishedAt,omitzero"`
	cancel     context.CancelFunc
}

// New returns a Service using the real AWS SDK and the AWS CLI's token cache.
func New(paths onboard.Paths, conn *connect.Manager, log *slog.Logger) (*Service, error) {
	api := onboard.SDK{}
	auth, err := onboard.NewAuth(api)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{Paths: paths, API: api, Auth: auth, Conn: conn, Log: log, Tools: onboard.CheckTools, Look: onboard.LookTool,
		BaseCtx: context.Background(), login: loginJob{State: "idle"}, discovery: discoveryJob{State: "idle"}}, nil
}

// Status is the onboarding overview the UI polls.
type Status struct {
	Tools     []onboard.Tool    `json:"tools"`
	SSO       onboard.SSOConfig `json:"sso"`
	SignedIn  bool              `json:"signedIn"`
	ExpiresAt *time.Time        `json:"expiresAt,omitempty"`
	Login     loginJob          `json:"login"`
	Discovery discoveryJob      `json:"discovery"`
	Paths     map[string]string `json:"paths"`
	Accounts  int               `json:"accounts"`
	Clusters  int               `json:"clusters"`
	Configure int               `json:"configured"`
	ScannedAt *time.Time        `json:"scannedAt,omitempty"`
	// STS lists accounts signed in with pasted credentials.
	STS []STSStatus `json:"sts"`
}

// STSStatus describes one account's pasted credentials (never the keys).
type STSStatus struct {
	AccountID string     `json:"accountId"`
	Name      string     `json:"name"`
	Identity  string     `json:"identity"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Expired   bool       `json:"expired"`
}

func (s *Service) status(ctx context.Context, withTools bool) (*Status, error) {
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return nil, err
	}
	out := &Status{SSO: st.SSO, Accounts: len(st.Accounts), Clusters: len(st.Clusters),
		Paths: map[string]string{"awsConfig": s.Paths.AWSConfig, "kubeconfig": s.Paths.Kubeconfig, "state": s.Paths.State, "tokenCache": s.Auth.CacheFile, "credentials": s.Paths.AWSCredentials}}
	for _, c := range st.Clusters {
		if c.Configured {
			out.Configure++
		}
	}
	out.STS = []STSStatus{}
	for _, a := range st.Accounts {
		if a.Auth == onboard.AuthSTS {
			out.STS = append(out.STS, STSStatus{AccountID: a.ID, Name: a.Name, Identity: a.Identity, ExpiresAt: a.Expires,
				Expired: a.Expires != nil && time.Now().After(*a.Expires)})
		}
	}
	if !st.ScannedAt.IsZero() {
		t := st.ScannedAt
		out.ScannedAt = &t
	}
	if st.SSO.StartURL != "" {
		ok, exp := s.Auth.Status(st.SSO)
		out.SignedIn = ok
		if !exp.IsZero() {
			out.ExpiresAt = &exp
		}
	}
	if withTools {
		out.Tools = s.Tools(ctx)
	}
	s.mu.Lock()
	out.Login, out.Discovery = s.login, s.discovery
	s.mu.Unlock()
	return out, nil
}

// StartLogin begins an SSO device sign-in and waits for it in the background.
func (s *Service) StartLogin(ctx context.Context, c onboard.SSOConfig) (*loginJob, error) {
	c.StartURL = strings.TrimSpace(c.StartURL)
	c.Region = strings.TrimSpace(c.Region)
	dev, err := s.Auth.Start(ctx, c)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return nil, err
	}
	if st.SSO != c {
		// A different organisation: forget the old one's accounts and clusters.
		if st.SSO.StartURL != "" && !strings.EqualFold(st.SSO.StartURL, c.StartURL) {
			st.Accounts, st.Problems = nil, nil
		}
		st.SSO = c
		if err := onboard.SaveState(s.Paths, st); err != nil {
			return nil, err
		}
	}
	if s.login.cancel != nil {
		s.login.cancel()
	}
	jobCtx, cancel := context.WithTimeout(s.BaseCtx, time.Until(dev.ExpiresAt)+time.Minute)
	s.login = loginJob{State: "pending", Device: dev, cancel: cancel}
	go func() {
		defer cancel()
		_, err := s.Auth.Wait(jobCtx, dev)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.login.Device != dev {
			return // superseded by a newer sign-in
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				s.login = loginJob{State: "idle"}
				return
			}
			s.login = loginJob{State: "error", Error: err.Error()}
			return
		}
		s.login = loginJob{State: "done"}
		s.Log.Info("signed in to AWS SSO", "startUrl", c.StartURL)
	}()
	j := s.login
	return &j, nil
}

// CancelLogin stops waiting for a sign-in.
func (s *Service) CancelLogin() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.login.cancel != nil {
		s.login.cancel()
	}
	s.login = loginJob{State: "idle"}
}

// Logout forgets the SSO token.
func (s *Service) Logout() error {
	s.CancelLogin()
	_ = onboard.ClearTokenCache(s.Paths)
	return s.Auth.Logout()
}

// PasteSTS checks pasted credentials, stores them in the Kurix credentials
// file and adds (or refreshes) their account, ready for discovery.
func (s *Service) PasteSTS(ctx context.Context, text, name string) (*onboard.Account, error) {
	c, err := onboard.ParseSTS(text)
	if err != nil {
		return nil, err
	}
	id, err := onboard.VerifySTS(ctx, s.API, c)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return nil, err
	}
	acct := onboard.STSAccount(id, name, c)
	if old := st.Account(id.Account); old != nil {
		if old.UsesSSO() {
			return nil, errors.New("account " + id.Account + " is already connected through AWS SSO")
		}
		if strings.TrimSpace(name) == "" {
			acct.Name = old.Name
		}
		acct.Skip = false
		*old = acct
	} else {
		st.Accounts = append(st.Accounts, acct)
	}
	if err := onboard.SaveSTS(s.Paths, id.Account, c); err != nil {
		return nil, err
	}
	_ = onboard.ClearTokenCache(s.Paths)
	if err := onboard.SaveState(s.Paths, st); err != nil {
		return nil, err
	}
	s.Log.Info("added pasted AWS credentials", "account", id.Account, "identity", id.Arn)
	return &acct, nil
}

// ForgetSTS removes an account's pasted credentials, the account, and the
// clusters found in it that are not configured.
func (s *Service) ForgetSTS(accountID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return err
	}
	a := st.Account(accountID)
	if a == nil || a.Auth != onboard.AuthSTS {
		return errors.New("no pasted credentials for account " + accountID)
	}
	accounts := st.Accounts[:0]
	for _, x := range st.Accounts {
		if x.ID != accountID {
			accounts = append(accounts, x)
		}
	}
	st.Accounts = accounts
	if err := onboard.RemoveSTS(s.Paths, accountID); err != nil {
		return err
	}
	_ = onboard.ClearTokenCache(s.Paths)
	return onboard.SaveState(s.Paths, st)
}

func (s *Service) signedInState(ctx context.Context) (*onboard.State, string, error) {
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return nil, "", err
	}
	if st.SSO.StartURL == "" {
		return nil, "", onboard.ErrNotSignedIn
	}
	tok, err := s.Auth.Token(ctx, st.SSO)
	if err != nil {
		return nil, "", err
	}
	return st, tok.AccessToken, nil
}

// Accounts lists the accounts and roles from SSO (refresh) or from the
// last listing, with the user's role choices.
func (s *Service) Accounts(ctx context.Context, refresh bool) (*onboard.State, error) {
	saved, err := onboard.LoadState(s.Paths)
	if err != nil {
		return nil, err
	}
	if !refresh && len(saved.Accounts) > 0 {
		return saved, nil
	}
	if saved.SSO.StartURL == "" && len(saved.Accounts) > 0 {
		return saved, nil // pasted credentials only: nothing to list
	}
	st, tok, err := s.signedInState(ctx)
	if err != nil {
		return nil, err
	}
	fresh, err := onboard.ListAccounts(ctx, s.API.SSO(st.SSO.Region), tok)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err = onboard.LoadState(s.Paths)
	if err != nil {
		return nil, err
	}
	st.Accounts = onboard.MergeAccounts(fresh, st.Accounts, nil)
	if err := onboard.SaveState(s.Paths, st); err != nil {
		return nil, err
	}
	return st, nil
}

// Choice is the user's pick for one account.
type Choice struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	Skip bool   `json:"skip"`
}

// SaveChoices stores role and skip choices and the regions to scan.
func (s *Service) SaveChoices(choices []Choice, regions []string) (*onboard.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return nil, err
	}
	for _, c := range choices {
		a := st.Account(c.ID)
		if a == nil {
			continue
		}
		a.Skip = c.Skip
		if c.Role != "" {
			ok := false
			for _, r := range a.Roles {
				ok = ok || r == c.Role
			}
			if !ok {
				return nil, errors.New("role " + c.Role + " is not available in account " + a.Name)
			}
			a.Role = c.Role
		}
	}
	if regions != nil {
		st.Regions = cleanRegions(regions)
	}
	if err := onboard.SaveState(s.Paths, st); err != nil {
		return nil, err
	}
	return st, nil
}

func cleanRegions(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, r := range in {
		r = strings.TrimSpace(strings.ToLower(r))
		if r != "" && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// StartDiscovery scans the chosen accounts in the background.
func (s *Service) StartDiscovery(ctx context.Context) error {
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return err
	}
	needSSO := false
	for _, a := range st.Accounts {
		needSSO = needSSO || (!a.Skip && a.UsesSSO())
	}
	if needSSO {
		if st, _, err = s.signedInState(ctx); err != nil {
			return err
		}
	}
	if len(st.Accounts) == 0 {
		return errors.New("sign in with AWS SSO or paste credentials first")
	}
	s.mu.Lock()
	if s.discovery.State == "running" {
		s.mu.Unlock()
		return errors.New("discovery is already running")
	}
	jobCtx, cancel := context.WithTimeout(s.BaseCtx, 20*time.Minute)
	s.discovery = discoveryJob{State: "running", StartedAt: time.Now().UTC(), cancel: cancel}
	s.mu.Unlock()

	d := &onboard.Discoverer{
		API: s.API, SSO: st.SSO, Token: s.Auth.TokenFunc(st.SSO), Regions: st.Regions,
		STS: func(id string) aws.CredentialsProvider { return onboard.STSProvider(s.Paths, id) },
		Progress: func(p onboard.Progress) {
			s.mu.Lock()
			s.discovery.Progress = p
			s.mu.Unlock()
		},
	}
	accounts := st.Accounts
	go func() {
		defer cancel()
		res, err := d.Run(jobCtx, accounts)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.discovery.FinishedAt = time.Now().UTC()
		s.discovery.cancel = nil
		if err != nil {
			s.discovery.State, s.discovery.Error = "error", err.Error()
			return
		}
		if err := s.saveResult(res); err != nil {
			s.discovery.State, s.discovery.Error = "error", err.Error()
			return
		}
		s.discovery.State = "done"
		s.Log.Info("EKS discovery finished", "accounts", res.AccountsScanned, "clusters", len(res.Clusters), "problems", len(res.Problems))
	}()
	return nil
}

// saveResult merges a discovery result into the state, keeping the
// configuration of clusters that are still there. Callers hold s.mu.
func (s *Service) saveResult(res *onboard.Result) error {
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return err
	}
	st.Clusters = onboard.MergeClusters(res.Clusters, st.Clusters)
	st.Problems = res.Problems
	st.ScannedAt = res.ScannedAt
	st.ScannedAccounts = res.AccountsScanned
	return onboard.SaveState(s.Paths, st)
}

// CancelDiscovery stops a running discovery.
func (s *Service) CancelDiscovery() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.discovery.cancel != nil {
		s.discovery.cancel()
	}
}

// Configure writes contexts for the selected clusters.
func (s *Service) Configure(sel []onboard.Selection) ([]onboard.Configured, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := onboard.LoadState(s.Paths)
	if err != nil {
		return nil, err
	}
	return onboard.Configure(s.Paths, st, sel, onboard.Tools{AWS: s.Look("aws"), Kurix: onboard.SelfPath()})
}
