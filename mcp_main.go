package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"gopurr/internal/app"
	"gopurr/internal/mcp"
)

// runMCP is the MCP stdio server entry point (`Gopurr --mcp`). AI clients
// launch it directly; stdout carries the protocol, so every diagnostic
// goes to stderr and --home defaults to the normal app data directory
// (GOPURR_HOME is honored through app.DataDirectory).
func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	home := fs.String("home", "", "Gopurr data directory (default: app data directory)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := *home
	if dir == "" {
		resolved, err := app.DataDirectory()
		if err != nil {
			return err
		}
		dir = resolved
	} else {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		dir = abs
	}
	fmt.Fprintf(os.Stderr, "gopurr mcp: serving on stdio (home %s)\n", dir)
	return mcp.Serve(context.Background(), mcp.NewCompositeBackend(dir), os.Stdin, os.Stdout)
}
