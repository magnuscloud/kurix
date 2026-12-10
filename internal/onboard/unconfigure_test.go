package onboard

import (
	"testing"
	"time"
)

func TestHiddenSurvivesRescan(t *testing.T) {
	saved := []Cluster{{ID: "1/r/a", Hidden: true}, {ID: "1/r/b", Configured: true, Access: AccessDirect, Context: "x"}}
	fresh := []Cluster{{ID: "1/r/a"}, {ID: "1/r/b"}}
	got := MergeClusters(fresh, saved)
	if !got[0].Hidden || got[0].Configured {
		t.Fatalf("removed cluster must stay removed: %+v", got[0])
	}
	if !got[1].Configured || got[1].Hidden {
		t.Fatalf("saved cluster must stay saved: %+v", got[1])
	}
}

func TestUnconfigureUnknown(t *testing.T) {
	if err := Unconfigure(Paths{}, &State{}, "nope"); err == nil {
		t.Fatal("expected an error for an unknown cluster")
	}
}

func TestChosenBastionBeatsWayfinderHint(t *testing.T) {
	pin := []Bastion{{ID: "i-wf", Score: 10000}}
	saved := []Cluster{{ID: "1/r/a", Configured: true, Access: AccessSSM, Bastion: "i-mine", BastionPinned: true}}
	got := MergeClusters([]Cluster{{ID: "1/r/a", Bastions: pin}}, saved)
	if got[0].Bastion != "i-mine" {
		t.Fatalf("a chosen bastion must survive a rescan: %s", got[0].Bastion)
	}
	saved[0].BastionPinned = false
	got = MergeClusters([]Cluster{{ID: "1/r/a", Bastions: pin}}, saved)
	if got[0].Bastion != "i-wf" {
		t.Fatalf("Wayfinder's bastion should win when none was chosen: %s", got[0].Bastion)
	}
}

func TestDirectAccessOnPrivateCluster(t *testing.T) {
	dir := t.TempDir()
	p := Paths{Home: dir, AWSConfig: dir + "/aws/config", AWSCredentials: dir + "/aws/cred", Kubeconfig: dir + "/kubeconfig", State: dir + "/setup.json"}
	s := &State{SSO: SSOConfig{StartURL: "https://x.awsapps.com/start", Region: "us-east-1"}, Clusters: []Cluster{{
		ID: "1/r/a", AccountID: "1", Role: "R", Region: "r", Name: "a", Endpoint: "https://A.eks.amazonaws.com", CAData: "Zm9v",
		PrivateAccess: true, Access: AccessSSM, Bastion: "i-0123456789abcdef0", LocalPort: 16443, Configured: true, Context: "c"}}}
	out, err := Configure(p, s, []Selection{{ID: "1/r/a", Access: AccessDirect}}, Tools{})
	if err != nil || out[0].Access != AccessDirect || out[0].Bastion != "" {
		t.Fatalf("direct must be allowed on a private cluster: %v %+v", err, out)
	}
}

func TestBastionFollowsNameTag(t *testing.T) {
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	all := []instance{
		{id: "i-old", name: "bastion", state: "running", ssm: "Online", vpc: "vpc-a", launched: old},
		{id: "i-new", name: "bastion", state: "running", ssm: "Online", vpc: "vpc-a", launched: old.Add(24 * time.Hour)},
		{id: "i-other-vpc", name: "bastion", state: "running", ssm: "Online", vpc: "vpc-b", launched: old.Add(48 * time.Hour)},
		{id: "i-offline", name: "bastion", state: "running", ssm: "ConnectionLost", vpc: "vpc-a", launched: old.Add(72 * time.Hour)},
	}
	if id, ok := pickByName(all, "bastion", "vpc-a"); !ok || id != "i-new" {
		t.Fatalf("want the newest running, online instance in the VPC: %q %v", id, ok)
	}
	if _, ok := pickByName(all, "gone", "vpc-a"); ok {
		t.Fatal("no instance carries that name")
	}
}

func TestBastionNameSavedAndMigrated(t *testing.T) {
	dir := t.TempDir()
	p := Paths{Home: dir, AWSConfig: dir + "/aws/config", AWSCredentials: dir + "/aws/cred", Kubeconfig: dir + "/kubeconfig", State: dir + "/setup.json"}
	s := &State{SSO: SSOConfig{StartURL: "https://x.awsapps.com/start", Region: "us-east-1"}, Clusters: []Cluster{{
		ID: "1/r/a", AccountID: "1", Role: "R", Region: "r", Name: "a", Endpoint: "https://A.eks.amazonaws.com", CAData: "Zm9v", PrivateAccess: true,
		Bastions: []Bastion{{ID: "i-0123456789abcdef0", Name: "eks-bastion", State: "running", SSM: "Online"}}}}}
	if _, err := Configure(p, s, []Selection{{ID: "1/r/a", Access: AccessSSM, Bastion: "i-0123456789abcdef0"}}, Tools{}); err != nil {
		t.Fatal(err)
	}
	if s.Clusters[0].BastionName != "eks-bastion" {
		t.Fatalf("a chosen candidate is saved by its Name tag: %q", s.Clusters[0].BastionName)
	}
	// An older state with only the ID gets the name when loaded.
	s.Clusters[0].BastionName = ""
	if err := SaveState(p, s); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(p)
	if err != nil || got.Clusters[0].BastionName != "eks-bastion" {
		t.Fatalf("migration: %v %q", err, got.Clusters[0].BastionName)
	}
}
