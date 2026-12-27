// Package version holds build metadata. Release builds override it with
// -ldflags "-X github.com/universal-recovery-engine/ure/internal/version.Version=...".
package version

var (
	Version   = "0.1.0"
	Commit    = "dev"
	BuildDate = "unknown"
)
