// Command clipdepot is a local clipboard history manager with a CLI and an MCP server.
package main

import (
	"os"

	"clipdepot/internal/cli"
)

var (
	version = "dev"
	commit  = ""
)

func main() {
	cli.Version, cli.Commit = version, commit
	os.Exit(cli.Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
