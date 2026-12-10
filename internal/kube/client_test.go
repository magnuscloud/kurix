package kube

import "testing"

func TestIsLoopback(t *testing.T) {
	for host, want := range map[string]bool{
		"https://127.0.0.1:16443":                        true,
		"https://localhost:16443":                        true,
		"https://ABC.gr7.eu-central-1.eks.amazonaws.com": false,
		"": false,
	} {
		if got := isLoopback(host); got != want {
			t.Errorf("%q: got %v want %v", host, got, want)
		}
	}
}
