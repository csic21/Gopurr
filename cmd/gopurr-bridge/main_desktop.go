//go:build cgo && desktoponly

package main

// The Catalyst archive only needs the desktop process bridge. Keeping this
// entry point free of sdk/engine prevents the UI application from linking a
// second copy of the proxy engine.
func main() {}
