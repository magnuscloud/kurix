// Package explain is the extension point for "Explain this": an optional
// AI summary of a root-cause report.
//
// Kurix's diagnosis never depends on it. The rule engine finds the causes;
// a Provider may only restate them in plain language, and it receives
// nothing but the report's own evidence bundle, so it cannot introduce a
// cause the evidence does not support. No provider is bundled: the button
// in the UI stays hidden until one is configured.
package explain

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/magnuscloud/kurix/internal/rca"
)

// Provider turns a report into a short explanation.
type Provider interface {
	// Name identifies the provider and model, e.g. "bedrock/claude".
	Name() string
	// Explain receives the system instructions and the evidence bundle
	// (JSON) and returns Markdown.
	Explain(ctx context.Context, instructions, evidence string) (string, error)
}

// ErrNotConfigured means no provider is set up.
var ErrNotConfigured = errors.New(`"Explain this" is not configured: no AI endpoint is set`)

// Instructions constrain the model to the evidence.
const Instructions = `You explain a Kubernetes root-cause report to an on-call engineer.
Use ONLY the JSON evidence you are given. Do not suggest causes that are not
listed in "causes". If the verdict is "unknown", say so and point to the
error lines and events; do not speculate. Quote log lines and events
verbatim when you cite them. Keep it under 200 words, in Markdown, and end
with the suggested fixes exactly as listed. Never claim a fix was applied.`

// Bundle is the evidence handed to a provider: the report itself, which
// already holds no Secret values.
func Bundle(r *rca.Report) (string, error) {
	b, err := json.Marshal(r)
	return string(b), err
}

// Explainer wraps a provider.
type Explainer struct{ P Provider }

// Enabled reports whether "Explain this" is available.
func (e *Explainer) Enabled() bool { return e != nil && e.P != nil }

// Explain asks the provider to explain the report.
func (e *Explainer) Explain(ctx context.Context, r *rca.Report) (string, error) {
	if !e.Enabled() {
		return "", ErrNotConfigured
	}
	ev, err := Bundle(r)
	if err != nil {
		return "", err
	}
	out, err := e.P.Explain(ctx, Instructions, ev)
	return strings.TrimSpace(out), err
}

// FromEnv returns the configured provider, or nil. Providers (Amazon
// Bedrock, Azure OpenAI, Anthropic, a local model) register here when they
// are added; none is bundled yet, so this always returns nil today.
func FromEnv() *Explainer {
	for _, f := range registry {
		if p := f(); p != nil {
			return &Explainer{P: p}
		}
	}
	return nil
}

var registry []func() Provider

// Register adds a provider factory that returns nil when not configured.
func Register(f func() Provider) { registry = append(registry, f) }
