// Package version reports the analyzer's version, set at build time:
//
//	go build -ldflags "-X github.com/SziNo/aiops-platform-template/apps/analyzer/internal/version.Commit=$(git rev-parse --short HEAD)"
package version

import "fmt"

// Version is the analyzer's release; Commit is the git commit it was built from ("dev" in a local build).
var (
	Version = "0.0.1"
	Commit  = "dev"
)

// String returns "aiops-analyzer <version> (<commit>)", the line that -version prints.
func String() string {
	return fmt.Sprintf("aiops-analyzer %s (%s)", Version, Commit)
}
