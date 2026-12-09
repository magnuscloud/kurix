package inspect

import (
	"context"
	"errors"
)

// ErrNotConnected is returned by Unavailable for every request.
type ErrNotConnected struct{ Reason error }

func (e *ErrNotConnected) Error() string { return "no cluster connected: " + e.Reason.Error() }
func (e *ErrNotConnected) Unwrap() error { return e.Reason }

// IsNotConnected reports whether err means no cluster is connected.
func IsNotConnected(err error) bool {
	var nc *ErrNotConnected
	return errors.As(err, &nc)
}

// Unavailable stands in for an Inspector when Kurix could not connect to a
// cluster. It lets `kurix serve` start and the UI explain what to do,
// instead of the process exiting.
type Unavailable struct{ Reason error }

func (u Unavailable) err() error { return &ErrNotConnected{Reason: u.Reason} }

func (u Unavailable) Health(context.Context) (*ClusterHealth, error) { return nil, u.err() }
func (u Unavailable) Nodes(context.Context) ([]NodeInfo, error)      { return nil, u.err() }
func (u Unavailable) Pods(context.Context, string) ([]PodInfo, error) {
	return nil, u.err()
}
func (u Unavailable) Deployments(context.Context, string) ([]DeploymentInfo, error) {
	return nil, u.err()
}
func (u Unavailable) Events(context.Context, EventFilter) ([]EventInfo, error) {
	return nil, u.err()
}
