// Package explore is Kurix's read-only resource explorer: it lists any
// resource type the cluster serves (custom resources included), and
// describes or dumps any single object, the way k9s and kubectl get, describe
// and -o yaml do. Everything here only issues GET and LIST requests.
//
// Secret values are never returned: see Mask.
package explore

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ResourceType is one kind of object the API server serves.
type ResourceType struct {
	// ID names the type in URLs, kubectl style: "pods", "deployments.apps",
	// "certificates.cert-manager.io".
	ID         string   `json:"id"`
	Group      string   `json:"group"`
	Version    string   `json:"version"`
	Kind       string   `json:"kind"`
	Resource   string   `json:"resource"` // plural
	Singular   string   `json:"singular,omitempty"`
	ShortNames []string `json:"shortNames,omitempty"`
	Namespaced bool     `json:"namespaced"`
	// Custom marks types that come from CRDs or aggregated APIs rather than
	// from Kubernetes itself.
	Custom bool `json:"custom"`
}

// Column is one column of a Table. Priority 0 columns are shown by default;
// higher ones are the "wide" columns of kubectl get -o wide.
type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	Priority int    `json:"priority,omitempty"`
}

// Row is one object of a Table.
type Row struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	Cells     []any  `json:"cells"`
}

// Table is one page of a list, with the columns the API server's printer
// gives that type (the same ones kubectl get shows).
type Table struct {
	Type    ResourceType `json:"type"`
	Columns []Column     `json:"columns"`
	Rows    []Row        `json:"rows"`
	// Continue is non-empty when more objects follow; pass it back to get
	// the next page.
	Continue string `json:"continue,omitempty"`
	// Remaining is how many objects follow, when the server says.
	Remaining *int64 `json:"remaining,omitempty"`
	// Scanned is how many objects were read to build this page (more than
	// len(Rows) when a search narrowed them).
	Scanned int `json:"scanned"`
}

// ListOptions selects a page of objects.
type ListOptions struct {
	Namespace     string // "" for all namespaces
	LabelSelector string
	FieldSelector string
	Limit         int64 // page size; 0 means DefaultLimit
	Continue      string
	// Query keeps only the rows whose name, namespace or cells contain it
	// (case-insensitive). Pages are read until Limit rows match or
	// MaxScan objects were read.
	Query string
}

const (
	// DefaultLimit is the page size: large lists are always paged, because
	// one huge response over an SSM tunnel is what times out.
	DefaultLimit = 500
	// MaxScan bounds how much a search reads.
	MaxScan = 5000
)

// Event is one Kubernetes event about an object.
type Event struct {
	Type     string    `json:"type"`
	Reason   string    `json:"reason"`
	Message  string    `json:"message"`
	Count    int32     `json:"count"`
	Source   string    `json:"source,omitempty"`
	LastSeen time.Time `json:"lastSeen"`
}

// Backend is what the explorer needs from a cluster. The real one talks to
// the API server (see KubeBackend); the demo cluster has its own.
type Backend interface {
	// Discover lists the served resource types.
	Discover(ctx context.Context) ([]ResourceType, error)
	// List returns one page of objects. It never reads more than one page.
	List(ctx context.Context, rt ResourceType, o ListOptions) (*Table, error)
	// Get returns one object as the API server serves it.
	Get(ctx context.Context, rt ResourceType, namespace, name string) (map[string]any, error)
	// ObjectEvents returns the events about one object, newest first.
	ObjectEvents(ctx context.Context, namespace, kind, name string) ([]Event, error)
}

// Errors the API maps to HTTP statuses.
var (
	ErrUnknownType = errors.New("unknown resource type")
	ErrBadRequest  = errors.New("bad request")
)

// APIError is an error answer from the Kubernetes API server.
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string { return e.Message }

func badRequest(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, a...))
}
