package onboard

import (
	"errors"
	"strings"
	"testing"
)

func TestTunnelErrorClassification(t *testing.T) {
	denied := &TunnelError{Bastion: "i-1", Output: "An error occurred (AccessDeniedException) when calling the StartSession operation: User x is not authorized to perform: ssm:StartSession"}
	if !denied.Denied() || denied.Offline() || denied.SignedOut() {
		t.Fatal("access denied misclassified")
	}
	if !(&TunnelError{Output: "An error occurred (TargetNotConnected)"}).Offline() {
		t.Fatal("offline missed")
	}
	if !(&TunnelError{Output: "The SSO session associated with this profile has expired"}).SignedOut() {
		t.Fatal("expired sign-in missed")
	}
	msg := ExplainTunnel(Cluster{Name: "dev", Role: "Platform-Ops"}, denied, []string{"i-1", "i-2"}).Error()
	for _, want := range []string{"Platform-Ops", "i-1, i-2", "kurix:bastion=true", "Nothing was changed"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message lacks %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "AccessDeniedException") {
		t.Fatal("raw AWS error leaked")
	}
	other := errors.New("boom")
	if ExplainTunnel(Cluster{}, other, nil) != other {
		t.Fatal("unrelated errors must pass through")
	}
}
