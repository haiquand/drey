// Package version provides build and version metadata for Drey binaries.
package version

import "fmt"

// Version is overridden at build time via -ldflags.
var Version = "0.0.0-dev"

// Info returns a formatted component version string.
func Info(component string) string {
	return fmt.Sprintf("%s %s", component, Version)
}
