// Command mcp-check runs contract tests against stdio MCP servers.
package main

import (
	"os"

	"github.com/jdqniel/mcp-check/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
