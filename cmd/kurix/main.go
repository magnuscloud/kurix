// Command kurix is the Kurix CLI and API server.
package main

import (
	"os"

	"github.com/magnuscloud/kurix/internal/cli"
)

func main() {
	if err := cli.NewRootCommand().Execute(); err != nil {
		os.Exit(1)
	}
}
