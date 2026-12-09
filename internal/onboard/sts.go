package onboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// Pasted STS credentials are the second way to sign in: the user pastes the
// temporary keys their AWS access portal (or `aws sts ...`) shows, Kurix
// checks them with sts:GetCallerIdentity and keeps them in its own
// credentials file (~/.kurix/aws/credentials, readable only by the user,
// never in the repo). The account then works like an SSO account: it is
// scanned by discovery and gets kubeconfig contexts, through a profile that
// reads those keys.

// STSRole is the role name Kurix records for accounts signed in with pasted
// credentials; it makes their profile kurix-<account>-sts.
const STSRole = "sts"

// STSCredentials are pasted temporary (or long-term) AWS keys.
type STSCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Region          string
	Expires         time.Time // zero when the paste did not say
}

// Temporary reports whether these are session credentials.
func (c STSCredentials) Temporary() bool { return c.SessionToken != "" }

// Provider serves the keys to AWS clients.
func (c STSCredentials) Provider() aws.CredentialsProvider {
	return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		if !c.Expires.IsZero() && time.Now().After(c.Expires) {
			return aws.Credentials{}, ErrSTSExpired
		}
		return aws.Credentials{AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken,
			Source: "KurixPastedSTS", CanExpire: !c.Expires.IsZero(), Expires: c.Expires}, nil
	})
}

// ErrSTSExpired means pasted credentials have run out.
var ErrSTSExpired = errors.New("the pasted AWS credentials have expired: paste fresh ones in Connect AWS (or run `kurix aws sts`)")

var (
	stsLineRE = regexp.MustCompile(`(?i)^\s*(?:\$env:|export\s+|set\s+)?"?(aws_access_key_id|aws_secret_access_key|aws_session_token|aws_security_token|aws_region|aws_default_region|region|aws_credential_expiration|expiration)"?\s*[=:]\s*["']?([^"'\s;,]+)["']?`)
	keyIDRE   = regexp.MustCompile(`^(AKIA|ASIA)[A-Z0-9]{12,124}$`)
)

// ParseSTS reads credentials in any of the shapes people copy: PowerShell
// ($Env:AWS_ACCESS_KEY_ID="..."), bash (export AWS_...=...), Windows cmd
// (set AWS_...=...), a credentials-file section (aws_access_key_id = ...),
// or the JSON from `aws sts get-session-token` / `assume-role` /
// `aws configure export-credentials`.
func ParseSTS(text string) (STSCredentials, error) {
	var c STSCredentials
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "{") {
		var j struct {
			Credentials *struct {
				AccessKeyID, SecretAccessKey, SessionToken, Expiration string
			} `json:"Credentials"`
			AccessKeyID     string `json:"AccessKeyId"`
			SecretAccessKey string `json:"SecretAccessKey"`
			SessionToken    string `json:"SessionToken"`
			Expiration      string `json:"Expiration"`
		}
		if err := json.Unmarshal([]byte(text), &j); err != nil {
			return c, fmt.Errorf("that looks like JSON but could not be read: %w", err)
		}
		if j.Credentials != nil {
			j.AccessKeyID, j.SecretAccessKey, j.SessionToken, j.Expiration = j.Credentials.AccessKeyID, j.Credentials.SecretAccessKey, j.Credentials.SessionToken, j.Credentials.Expiration
		}
		c = STSCredentials{AccessKeyID: j.AccessKeyID, SecretAccessKey: j.SecretAccessKey, SessionToken: j.SessionToken, Expires: parseTime(j.Expiration)}
	} else {
		for _, line := range strings.Split(text, "\n") {
			m := stsLineRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			set := func(dst *string) {
				if *dst == "" { // the first value wins (first profile in a credentials file)
					*dst = m[2]
				}
			}
			switch strings.ToLower(m[1]) {
			case "aws_access_key_id":
				set(&c.AccessKeyID)
			case "aws_secret_access_key":
				set(&c.SecretAccessKey)
			case "aws_session_token", "aws_security_token":
				set(&c.SessionToken)
			case "aws_region", "aws_default_region", "region":
				set(&c.Region)
			case "aws_credential_expiration", "expiration":
				if c.Expires.IsZero() {
					c.Expires = parseTime(m[2])
				}
			}
		}
	}
	switch {
	case c.AccessKeyID == "" && c.SecretAccessKey == "":
		return c, errors.New("no AWS keys found: paste the AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_SESSION_TOKEN lines")
	case c.AccessKeyID == "":
		return c, errors.New("AWS_ACCESS_KEY_ID is missing")
	case c.SecretAccessKey == "":
		return c, errors.New("AWS_SECRET_ACCESS_KEY is missing")
	case !keyIDRE.MatchString(c.AccessKeyID):
		return c, errors.New("AWS_ACCESS_KEY_ID does not look like an AWS access key (AKIA… or ASIA…)")
	case strings.HasPrefix(c.AccessKeyID, "ASIA") && c.SessionToken == "":
		return c, errors.New("these are temporary keys (ASIA…) but AWS_SESSION_TOKEN is missing")
	}
	if c.Region != "" && !regionRE.MatchString(c.Region) {
		c.Region = ""
	}
	return c, nil
}

func parseTime(s string) time.Time {
	for _, f := range []string{time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02 15:04:05-07:00"} {
		if t, err := time.Parse(f, strings.TrimSpace(s)); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// Identity is who a set of credentials signs in as.
type Identity struct {
	Account string `json:"account"`
	Arn     string `json:"arn"`
	UserID  string `json:"userId"`
}

// VerifySTS checks pasted credentials with sts:GetCallerIdentity.
func VerifySTS(ctx context.Context, api Factory, c STSCredentials) (Identity, error) {
	region := c.Region
	if region == "" {
		region = "us-east-1"
	}
	id, err := api.STS(accountConfig(region, c.Provider())).GetCallerIdentity(ctx)
	if errors.Is(err, ErrSTSExpired) {
		return Identity{}, err
	}
	if err != nil {
		switch errCode(err) {
		case "ExpiredToken", "ExpiredTokenException":
			return Identity{}, ErrSTSExpired
		case "InvalidClientTokenId", "SignatureDoesNotMatch", "UnrecognizedClientException":
			return Identity{}, fmt.Errorf("AWS did not accept these credentials (%s): copy them again, all three lines", errText(err))
		}
		return Identity{}, fmt.Errorf("checking the credentials: %s", errText(err))
	}
	return id, nil
}

// STSAccount is the account entry for pasted credentials.
func STSAccount(id Identity, name string, c STSCredentials) Account {
	name = strings.TrimSpace(name)
	if name == "" {
		name = id.Account
	}
	a := Account{ID: id.Account, Name: name, Roles: []string{STSRole}, Role: STSRole, Auth: AuthSTS, Identity: id.Arn}
	if !c.Expires.IsZero() {
		t := c.Expires
		a.Expires = &t
	}
	return a
}

// ---- the Kurix credentials file ------------------------------------------

func readCredentials(p Paths) (map[string]map[string]string, error) {
	b, err := os.ReadFile(p.AWSCredentials)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	var cur map[string]string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			cur = map[string]string{}
			out[strings.TrimSpace(line[1:len(line)-1])] = cur
		case cur != nil:
			if k, v, ok := strings.Cut(line, "="); ok {
				cur[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	return out, nil
}

func writeCredentials(p Paths, profiles map[string]map[string]string) error {
	if len(profiles) == 0 {
		err := os.Remove(p.AWSCredentials)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var b strings.Builder
	b.WriteString("# Written by Kurix for pasted AWS credentials. Readable only by you; never commit or share it.\n")
	names := make([]string, 0, len(profiles))
	for n := range profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(&b, "\n[%s]\n", n)
		keys := make([]string, 0, len(profiles[n]))
		for k := range profiles[n] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s = %s\n", k, profiles[n][k])
		}
	}
	return writeFileAtomic(p.AWSCredentials, []byte(b.String()))
}

// SaveSTS stores credentials for an account's kurix-<account>-sts profile.
func SaveSTS(p Paths, accountID string, c STSCredentials) error {
	all, err := readCredentials(p)
	if err != nil {
		return err
	}
	prof := map[string]string{"aws_access_key_id": c.AccessKeyID, "aws_secret_access_key": c.SecretAccessKey}
	if c.SessionToken != "" {
		prof["aws_session_token"] = c.SessionToken
	}
	if !c.Expires.IsZero() {
		prof["aws_credential_expiration"] = c.Expires.Format(time.RFC3339)
	}
	all[ProfileName(accountID, STSRole)] = prof
	return writeCredentials(p, all)
}

// LoadSTS reads the stored credentials for an account.
func LoadSTS(p Paths, accountID string) (STSCredentials, error) {
	all, err := readCredentials(p)
	if err != nil {
		return STSCredentials{}, err
	}
	prof, ok := all[ProfileName(accountID, STSRole)]
	if !ok || prof["aws_access_key_id"] == "" {
		return STSCredentials{}, fmt.Errorf("no pasted credentials for account %s: paste them in Connect AWS", accountID)
	}
	return STSCredentials{AccessKeyID: prof["aws_access_key_id"], SecretAccessKey: prof["aws_secret_access_key"],
		SessionToken: prof["aws_session_token"], Expires: parseTime(prof["aws_credential_expiration"])}, nil
}

// RemoveSTS forgets the credentials for one account, or for all when
// accountID is empty.
func RemoveSTS(p Paths, accountID string) error {
	if accountID == "" {
		return writeCredentials(p, nil)
	}
	all, err := readCredentials(p)
	if err != nil {
		return err
	}
	delete(all, ProfileName(accountID, STSRole))
	return writeCredentials(p, all)
}

// STSProvider is the credentials provider for an STS account, read from
// the credentials file each time so fresh pastes are picked up.
func STSProvider(p Paths, accountID string) aws.CredentialsProvider {
	return aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
		c, err := LoadSTS(p, accountID)
		if err != nil {
			return aws.Credentials{}, err
		}
		return c.Provider().Retrieve(ctx)
	})
}
