package onboard

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPrincipalMatches(t *testing.T) {
	cases := []struct {
		caller, entry string
		want          bool
	}{
		{"arn:aws:iam::111:root", "arn:aws:iam::111:root", true},
		{"arn:aws:iam::111:user/ops/alice", "arn:aws:iam::111:user/ops/alice", true},
		{"arn:aws:iam::111:user/alice", "arn:aws:iam::111:user/bob", false},
		{"arn:aws:sts::111:assumed-role/Admin/me@example.com", "arn:aws:iam::111:role/Admin", true},
		{"arn:aws:sts::111:assumed-role/Admin/me", "arn:aws:iam::111:role/team/Admin", true},
		{"arn:aws:sts::111:assumed-role/Admin/me", "arn:aws:iam::222:role/Admin", false},
		{"arn:aws:sts::111:assumed-role/Admin/me", "arn:aws:iam::111:role/ReadOnly", false},
	}
	for _, c := range cases {
		if got := PrincipalMatches(c.caller, c.entry); got != c.want {
			t.Errorf("PrincipalMatches(%s, %s) = %v", c.caller, c.entry, got)
		}
	}
}

func TestTunnelSessionID(t *testing.T) {
	tn := &Tunnel{out: &tail{max: 4096}}
	_, _ = tn.out.Write([]byte("\r\nStarting session with SessionId: root-0a1b2c3d4e5f.\r\nPort 16443 opened for sessionId root-0a1b2c3d4e5f.\r\n"))
	if got := tn.SessionID(); got != "root-0a1b2c3d4e5f" {
		t.Errorf("SessionID = %q", got)
	}
	var none *Tunnel
	if none.SessionID() != "" {
		t.Error("nil tunnel")
	}
}

func TestEKSTokenIsCached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake AWS CLI")
	}
	dir := t.TempDir()
	count := filepath.Join(dir, "calls")
	exp := time.Now().Add(14 * time.Minute).UTC().Format(time.RFC3339)
	script := "#!/bin/sh\necho x >> " + count + "\necho '{\"kind\":\"ExecCredential\",\"status\":{\"expirationTimestamp\":\"" + exp + "\",\"token\":\"k8s-aws-v1.abc\"}}'\n"
	fake := filepath.Join(dir, "aws")
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := PathsIn(filepath.Join(dir, "home"))
	env := []string{"AWS_PROFILE=kurix-1-sts", "PATH=" + os.Getenv("PATH")}
	for i := 0; i < 3; i++ {
		out, err := EKSToken(context.Background(), p, fake, "c", "us-east-1", env, nil)
		if err != nil || !strings.Contains(string(out), "k8s-aws-v1.abc") {
			t.Fatalf("%s %v", out, err)
		}
	}
	if b, _ := os.ReadFile(count); strings.Count(string(b), "x") != 1 {
		t.Errorf("aws called %d times, want 1", strings.Count(string(b), "x"))
	}
	// Close to expiry: fetch again.
	late := func() time.Time { return time.Now().Add(14 * time.Minute) }
	if _, err := EKSToken(context.Background(), p, fake, "c", "us-east-1", env, late); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(count); strings.Count(string(b), "x") != 2 {
		t.Error("an almost expired token must be refreshed")
	}
	// Another profile has its own entry.
	if _, err := EKSToken(context.Background(), p, fake, "c", "us-east-1", []string{"AWS_PROFILE=other"}, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(count); strings.Count(string(b), "x") != 3 {
		t.Error("tokens must be cached per profile")
	}
	if err := ClearTokenCache(p); err != nil {
		t.Fatal(err)
	}
}

func TestKubeconfigUsesKurixTokenCache(t *testing.T) {
	p := PathsIn(t.TempDir())
	st := &State{Accounts: []Account{{ID: "1", Name: "s", Role: STSRole, Auth: AuthSTS}}, Clusters: []Cluster{{
		ID: "1/us-east-1/c", AccountID: "1", AccountName: "s", Role: STSRole, Region: "us-east-1", Name: "c",
		Endpoint: "https://x.eks.amazonaws.com", CAData: caData, Recommended: AccessDirect}}}
	if _, err := Configure(p, st, []Selection{{ID: "1/us-east-1/c"}}, Tools{AWS: "/bin/aws", Kurix: "/opt/kurix"}); err != nil {
		t.Fatal(err)
	}
	kc, _ := os.ReadFile(p.Kubeconfig)
	for _, want := range []string{"command: /opt/kurix", "- token", "- --aws", "- /bin/aws", "- --cluster-name"} {
		if !strings.Contains(string(kc), want) {
			t.Errorf("kubeconfig misses %q:\n%s", want, kc)
		}
	}
}
