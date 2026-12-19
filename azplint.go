// Command azplint expands and lints Azure Pipelines YAML locally.
package main

import (
	"os"

	"github.com/azplint/azplint/internal/cli"
)

// version is set by the release build. Without it, go install gives the
// module's version, and a build from a clone the commit's.
var version string

func main() { os.Exit(cli.Run(version, os.Args[1:], os.Stdout, os.Stderr)) }
