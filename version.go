// Package perseus holds build-wide metadata for the module.
package perseus

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var versionFile string

// Version returns the service's semantic version (without a leading "v"),
// read from the VERSION file at the repository root. That file is the single
// source of truth; scripts/check-version.sh verifies everything else matches it.
func Version() string {
	return strings.TrimSpace(versionFile)
}
