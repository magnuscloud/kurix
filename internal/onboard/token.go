package onboard

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// EKS tokens from `aws eks get-token` are valid for about 15 minutes, but
// the AWS CLI takes 1–2 s to start each time. Kurix's kubeconfig calls
// `kurix aws token`, which reuses a cached token until a minute before it
// expires. The cache is in the Kurix home, readable only by the user.

// TokenCacheDir is where cached EKS tokens live.
func TokenCacheDir(p Paths) string { return filepath.Join(p.Home, "cache", "eks-tokens") }

// SelfPath is the running Kurix binary, for kubeconfig exec entries, or ""
// when it is a temporary `go run` build that will not be there later.
func SelfPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	tmp := os.TempDir()
	if strings.Contains(exe, "go-build") || (tmp != "" && strings.HasPrefix(exe, tmp) && strings.Contains(exe, "go-build")) {
		return ""
	}
	return exe
}

type execCredential struct {
	Status struct {
		ExpirationTimestamp time.Time `json:"expirationTimestamp"`
		Token               string    `json:"token"`
	} `json:"status"`
}

// EKSToken prints an ExecCredential for the cluster, from the cache when
// it is still good for at least a minute. env is the AWS CLI environment
// (the kubeconfig exec entry sets the profile and config files).
func EKSToken(ctx context.Context, p Paths, awsCLI, cluster, region string, env []string, now func() time.Time) ([]byte, error) {
	if now == nil {
		now = time.Now
	}
	key := sha1.Sum([]byte(strings.Join([]string{envValue(env, "AWS_PROFILE"), envValue(env, "AWS_CONFIG_FILE"), region, cluster}, "|")))
	file := filepath.Join(TokenCacheDir(p), hex.EncodeToString(key[:])+".json")
	if b, err := os.ReadFile(file); err == nil {
		var c execCredential
		if json.Unmarshal(b, &c) == nil && c.Status.Token != "" && c.Status.ExpirationTimestamp.After(now().Add(time.Minute)) {
			return b, nil
		}
	}
	if awsCLI == "" {
		awsCLI = LookTool("aws")
	}
	if awsCLI == "" {
		return nil, errors.New("the AWS CLI v2 is needed for EKS tokens: " + installHint("aws"))
	}
	cmd := exec.CommandContext(ctx, awsCLI, "eks", "get-token", "--cluster-name", cluster, "--region", region, "--output", "json")
	cmd.Env = env
	var stderr strings.Builder
	cmd.Stderr = &stderr
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if ssoExpiredText(msg) {
			return nil, fmt.Errorf("%w (aws eks get-token: %s)", ErrSessionExpired, msg)
		}
		return nil, fmt.Errorf("aws eks get-token: %v: %s", err, msg)
	}
	var c execCredential
	if json.Unmarshal(out, &c) == nil && c.Status.Token != "" {
		_ = writeFileAtomic(file, out) // a cache: failing to write it is not an error
	}
	return out, nil
}

func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

// ClearTokenCache removes cached EKS tokens (on sign-out or new credentials).
func ClearTokenCache(p Paths) error { return os.RemoveAll(TokenCacheDir(p)) }

// ClusterCredentials signs AWS calls as the identity a cluster was
// configured with: its pasted STS keys, or its SSO role (with the cached
// SSO token). Used to end SSM sessions without starting the AWS CLI.
func ClusterCredentials(p Paths, c Cluster) (aws.CredentialsProvider, error) {
	if c.Role == STSRole {
		return STSProvider(p, c.AccountID), nil
	}
	st, err := LoadState(p)
	if err != nil {
		return nil, err
	}
	if st.SSO.StartURL == "" {
		return nil, ErrNotSignedIn
	}
	auth, err := NewAuth(SDK{})
	if err != nil {
		return nil, err
	}
	return aws.NewCredentialsCache(roleCredentials{sso: SDK{}.SSO(st.SSO.Region), token: auth.TokenFunc(st.SSO), accountID: c.AccountID, role: c.Role}), nil
}

// ssoExpiredText recognises the AWS CLI's messages for an SSO sign-in that
// ran out or was revoked.
func ssoExpiredText(msg string) bool {
	m := strings.ToLower(msg)
	for _, k := range []string{"token has expired", "refresh failed", "session token not found or invalid", "sso session associated with this profile has expired", "unauthorizedexception"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}
