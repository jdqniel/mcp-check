// Command mockserver runs the mock MCP server on stdio.
package main

import (
	"os"

	"github.com/jdqniel/mcp-check/internal/mock"
)

func main() { mock.Serve(os.Stdin, os.Stdout, os.Getenv("MOCK_MODE")) }
