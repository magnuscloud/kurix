// Package version holds build metadata injected at link time via -ldflags.
package version

// These values are overridden at build time, for example:
//
//	go build -ldflags "-X github.com/magnuscloud/kurix/internal/version.Version=v0.1.0"
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)
