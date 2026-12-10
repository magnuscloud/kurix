package connect

import (
	"context"
	"sync"
	"time"
)

// ClusterCheck is the last connection check of one cluster context.
type ClusterCheck struct {
	Context   string    `json:"context"`
	State     string    `json:"state"` // checking, ok, failed
	Message   string    `json:"message,omitempty"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	TookMS    int64     `json:"tookMs,omitempty"`
}

func (m *Manager) setCheck(c ClusterCheck) {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	if m.checkMap == nil {
		m.checkMap = map[string]ClusterCheck{}
	}
	m.checkMap[c.Context] = c
}

// Checks returns the last check of every context that has one.
func (m *Manager) Checks() map[string]ClusterCheck {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	out := make(map[string]ClusterCheck, len(m.checkMap))
	for k, v := range m.checkMap {
		out[k] = v
	}
	return out
}

// CheckClusters tests the connection to each context in the background (the
// SSM tunnel, the AWS token and the API server answering), three at a time.
// It is read-only: a short-lived client is opened and closed. Contexts that
// are already being checked are skipped.
func (m *Manager) CheckClusters(contexts []string) {
	var todo []string
	for _, c := range contexts {
		if cur, ok := m.Checks()[c]; ok && cur.State == "checking" {
			continue
		}
		m.setCheck(ClusterCheck{Context: c, State: "checking"})
		todo = append(todo, c)
	}
	if len(todo) == 0 {
		return
	}
	go func() {
		sem := make(chan struct{}, 3)
		var wg sync.WaitGroup
		for _, name := range todo {
			wg.Add(1)
			sem <- struct{}{}
			go func(name string) {
				defer wg.Done()
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				start := time.Now()
				_, done, err := m.openForScan(ctx, name)
				res := ClusterCheck{Context: name, State: "ok", CheckedAt: time.Now().UTC(), TookMS: time.Since(start).Milliseconds()}
				if err != nil {
					res.State, res.Message = "failed", explainConnect(err)
				}
				if done != nil {
					done()
				}
				m.setCheck(res)
			}(name)
		}
		wg.Wait()
	}()
}

// explainConnect adds a next step to the usual Kubernetes-side failures.
func explainConnect(err error) string {
	msg := err.Error()
	switch {
	case contains(msg, "Unauthorized", "You must be logged in"):
		return "The API server did not accept your role. Ask the cluster owner to add an EKS access entry for it. (" + msg + ")"
	case contains(msg, "Forbidden"):
		return "Your role signed in but may not read this cluster. Ask the cluster owner for read access. (" + msg + ")"
	case contains(msg, "expired", "Token has expired", "SSO session"):
		return "Your AWS sign-in has expired. Sign in again above."
	}
	return msg
}

func contains(s string, subs ...string) bool {
	for _, x := range subs {
		for i := 0; i+len(x) <= len(s); i++ {
			if s[i:i+len(x)] == x {
				return true
			}
		}
	}
	return false
}
