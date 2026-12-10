package onboard

import (
	"os"
	"path/filepath"
	"testing"
)

const wfYAML = `version: 1
client: acme
auth:
  method: sso
  sso:
    start_url: https://acme.awsapps.com/start
    region: eu-central-1
accounts:
  - name: acme-dev
    id: "012345678901"
    region: eu-central-1
    role: Platform-Ops
    bastion_name: jump-host
  - name: acme-prod
    id: "111111111111"
    region: eu-central-1
    role: ReadOnly
    bastion: i-0aaa1111bbb22222c
resources:
  - name: eks-dev
    type: eks
    account: acme-dev
    cluster: dev-cluster
    mode: ssm-forward
    via: i-0ddd1111eee22222f
`

func TestWayfinderHints(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "acme.yaml"), []byte(wfYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	h := LoadWayfinder(dir)
	if h == nil || h.SSO.StartURL != "https://acme.awsapps.com/start" || h.SSO.Region != "eu-central-1" {
		t.Fatalf("sso: %+v", h)
	}
	if h.RoleFor("012345678901") != "Platform-Ops" {
		t.Fatal("role")
	}
	if id, _ := h.BastionFor("012345678901", "dev-cluster"); id != "i-0ddd1111eee22222f" {
		t.Fatalf("cluster via should win: %q", id)
	}
	if _, n := h.BastionFor("012345678901", "other"); n != "jump-host" {
		t.Fatalf("account bastion_name: %q", n)
	}
	if LoadWayfinder(t.TempDir()) != nil {
		t.Fatal("no files means nil")
	}
	var nilH *WayfinderHints
	if id, n := nilH.BastionFor("x", "y"); id != "" || n != "" {
		t.Fatal("nil hints")
	}
}

func TestPinBastion(t *testing.T) {
	all := []instance{
		{id: "i-0111", name: "other", state: "running", ssm: "Online", vpc: "vpc-a"},
		{id: "i-0222", name: "jump-host", state: "running", ssm: "Online", vpc: "vpc-b"},
	}
	base := []Bastion{{ID: "i-0111", State: "running", SSM: "Online"}}
	got := pinBastion(base, all, "", "jump-host")
	if len(got) != 2 || got[0].ID != "i-0222" || !got[0].Usable() {
		t.Fatalf("by name: %+v", got)
	}
	got = pinBastion(base, all, "i-0999", "")
	if got[0].ID != "i-0999" || len(got) != 2 {
		t.Fatalf("unlisted id: %+v", got)
	}
	if len(pinBastion(base, all, "", "nope")) != 1 {
		t.Fatal("unknown name must leave the list alone")
	}
}
