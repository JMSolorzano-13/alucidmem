// Command alucidmem is the CLI and MCP server entry point.
package main

import (
	"os"

	"github.com/JMSolorzano-13/alucidmem/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
