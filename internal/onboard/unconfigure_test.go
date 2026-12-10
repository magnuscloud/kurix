package onboard

import "testing"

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
