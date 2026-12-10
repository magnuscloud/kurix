// Package onboard connects Kurix to Amazon EKS clusters through AWS IAM
// Identity Center (SSO): sign in once, list the AWS accounts and roles the
// user can use, discover the EKS clusters (and bastion hosts for private
// clusters) across those accounts and regions, then write kubeconfig
// contexts so Kurix (and kubectl) can connect.
//
// Every AWS call made here is read-only (list and describe calls, plus SSO
// role credentials). Nothing here writes to a cluster.
//
// Files (all under the Kurix home, ~/.kurix by default, never in the repo):
//
//	aws/config       generated AWS CLI config: one sso-session and one profile per account/role
//	aws/setup.json   start URL, chosen roles, discovered accounts and clusters (no secrets)
//	kubeconfig       generated kubeconfig contexts, one per configured cluster
//
// The SSO access token is cached where the AWS CLI caches it
// (~/.aws/sso/cache/<sha1 of the session name>.json), so one sign-in serves
// Kurix, `aws eks get-token` and `aws ssm start-session`. The user's own
// ~/.aws/config and ~/.kube/config are never read or changed.
package onboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// SessionName names the AWS CLI sso-session Kurix uses, so its cached token
// stays separate from any session the user set up themselves.
const SessionName = "kurix"

// Paths are the files Kurix keeps for onboarding.
type Paths struct {
	Home      string // ~/.kurix
	AWSConfig string // ~/.kurix/aws/config
	// AWSCredentials holds pasted STS keys (0600, never in the repo).
	AWSCredentials string // ~/.kurix/aws/credentials
	State          string // ~/.kurix/aws/setup.json
	Kubeconfig     string // ~/.kurix/kubeconfig
}

// DefaultHome is $KURIX_HOME, or ~/.kurix.
func DefaultHome() (string, error) {
	if h := os.Getenv("KURIX_HOME"); h != "" {
		return h, nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding your home folder: %w", err)
	}
	return filepath.Join(u, ".kurix"), nil
}

// PathsIn returns the onboarding paths under home.
func PathsIn(home string) Paths {
	return Paths{
		Home:           home,
		AWSConfig:      filepath.Join(home, "aws", "config"),
		AWSCredentials: filepath.Join(home, "aws", "credentials"),
		State:          filepath.Join(home, "aws", "setup.json"),
		Kubeconfig:     filepath.Join(home, "kubeconfig"),
	}
}

// DefaultPaths returns the paths under DefaultHome.
func DefaultPaths() (Paths, error) {
	h, err := DefaultHome()
	if err != nil {
		return Paths{}, err
	}
	return PathsIn(h), nil
}

// SSOConfig is the organisation's IAM Identity Center portal.
type SSOConfig struct {
	StartURL string `json:"startUrl"`
	Region   string `json:"region"`
}

// Account is an AWS account the signed-in user can reach through SSO.
type Account struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Email string   `json:"email,omitempty"`
	Roles []string `json:"roles"`
	// Role is the permission set used for discovery and for the account's
	// kubeconfig contexts.
	Role string `json:"role,omitempty"`
	// Skip leaves the account out of discovery.
	Skip bool `json:"skip,omitempty"`
	// Auth is how Kurix signs in to the account: "" for SSO, or AuthSTS
	// for pasted credentials (then Identity and Expires describe them).
	Auth     string     `json:"auth,omitempty"`
	Identity string     `json:"identity,omitempty"`
	Expires  *time.Time `json:"expires,omitempty"`
}

// AuthSTS marks an account signed in with pasted STS credentials.
const AuthSTS = "sts"

// UsesSSO reports whether the account needs the SSO sign-in.
func (a Account) UsesSSO() bool { return a.Auth != AuthSTS }

// Access says how Kurix reaches a cluster's API server.
const (
	AccessDirect      = "direct"      // the endpoint is reachable from this machine
	AccessSSM         = "ssm"         // SSM port forward through a bastion host
	AccessUnreachable = "unreachable" // private endpoint and no usable bastion found
)

// Bastion is an EC2 instance that can forward to a private cluster endpoint
// through AWS Systems Manager (no SSH keys, no inbound ports).
type Bastion struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	State     string `json:"state"`
	PrivateIP string `json:"privateIp,omitempty"`
	VpcID     string `json:"vpcId,omitempty"`
	SameVPC   bool   `json:"sameVpc"`
	// SSM is the agent's ping status: Online, ConnectionLost, Inactive, or
	// "not managed" when the instance is not registered with SSM.
	SSM    string `json:"ssm"`
	Reason string `json:"reason"`
	Score  int    `json:"score"`
}

// Usable reports whether an SSM session can be started on the instance now.
func (b Bastion) Usable() bool { return b.State == "running" && b.SSM == "Online" }

// Cluster is a discovered EKS cluster.
type Cluster struct {
	ID            string   `json:"id"` // accountId/region/name
	AccountID     string   `json:"accountId"`
	AccountName   string   `json:"accountName"`
	Role          string   `json:"role"`
	Region        string   `json:"region"`
	Name          string   `json:"name"`
	Arn           string   `json:"arn,omitempty"`
	Version       string   `json:"version,omitempty"`
	Status        string   `json:"status,omitempty"`
	Endpoint      string   `json:"endpoint,omitempty"` // https URL
	CAData        string   `json:"caData,omitempty"`   // base64 PEM, public
	PublicAccess  bool     `json:"publicAccess"`
	PrivateAccess bool     `json:"privateAccess"`
	PublicCIDRs   []string `json:"publicCidrs,omitempty"`
	VpcID         string   `json:"vpcId,omitempty"`
	AuthMode      string   `json:"authMode,omitempty"`
	// AccessEntry says whether the cluster has an EKS access entry for the
	// SSO role: "found", "missing", or "unknown" (aws-auth ConfigMap only,
	// or the role may not list access entries).
	AccessEntry string    `json:"accessEntry,omitempty"`
	Bastions    []Bastion `json:"bastions,omitempty"`
	// Recommended is the access Kurix suggests from what it found.
	Recommended string   `json:"recommended"`
	Notes       []string `json:"notes,omitempty"`

	// Set by Configure.
	Access     string `json:"access,omitempty"`
	Bastion    string `json:"bastion,omitempty"`
	LocalPort  int    `json:"localPort,omitempty"`
	Context    string `json:"context,omitempty"`
	Configured bool   `json:"configured,omitempty"`
	// Hidden: the person removed the cluster from their list; scans do not
	// add it back.
	Hidden bool `json:"hidden,omitempty"`
	// BastionPinned: the person chose the bastion; rescans keep it.
	BastionPinned bool `json:"bastionPinned,omitempty"`
	// BastionName is the bastion's Name tag. With it, the tunnel finds the
	// bastion again by name when the instance is replaced (an Auto Scaling
	// group, a rebuild); Bastion is then just the last instance that worked.
	BastionName string `json:"bastionName,omitempty"`
}

// Problem is something discovery could not read. It is reported, not fatal.
type Problem struct {
	AccountID string `json:"accountId,omitempty"`
	Region    string `json:"region,omitempty"`
	Message   string `json:"message"`
}

// State is what onboarding remembers between runs. It holds no secrets.
type State struct {
	SSO             SSOConfig `json:"sso"`
	Regions         []string  `json:"regions,omitempty"` // empty: every region enabled in each account
	Accounts        []Account `json:"accounts,omitempty"`
	Clusters        []Cluster `json:"clusters,omitempty"`
	Problems        []Problem `json:"problems,omitempty"`
	ScannedAt       time.Time `json:"scannedAt,omitempty"`
	ScannedAccounts int       `json:"scannedAccounts,omitempty"`
}

// LoadState reads the state file; a missing file is an empty state.
func LoadState(p Paths) (*State, error) {
	b, err := os.ReadFile(p.State)
	if errors.Is(err, os.ErrNotExist) {
		return &State{}, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("reading %s: %w", p.State, err)
	}
	for i := range s.Clusters {
		syncBastionName(&s.Clusters[i])
	}
	return &s, nil
}

// SaveState writes the state file atomically, readable only by the user.
func SaveState(p Paths, s *State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p.State, append(b, '\n'))
}

// ClusterByContext finds the configured cluster behind a kubeconfig context.
func (s *State) ClusterByContext(name string) *Cluster {
	for i := range s.Clusters {
		if s.Clusters[i].Configured && s.Clusters[i].Context == name {
			return &s.Clusters[i]
		}
	}
	return nil
}

// Account returns the account with the given ID, or nil.
func (s *State) Account(id string) *Account {
	for i := range s.Accounts {
		if s.Accounts[i].ID == id {
			return &s.Accounts[i]
		}
	}
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_ = tmp.Chmod(0o600) // best effort on Windows, where the home folder is already private
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// syncBastionName gives a cluster that tunnels through a bastion known only
// by instance ID that instance's Name tag, when discovery saw one, so the
// choice survives the instance being replaced.
func syncBastionName(c *Cluster) {
	if c.Access != AccessSSM || c.Bastion == "" || c.BastionName != "" {
		return
	}
	for _, b := range c.Bastions {
		if b.ID == c.Bastion && b.Name != "" {
			c.BastionName = b.Name
			return
		}
	}
}
