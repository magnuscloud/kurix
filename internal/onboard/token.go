package onboard

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
		return nil, fmt.Errorf("aws eks get-token: %v: %s", err, strings.TrimSpace(stderr.String()))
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
