// Package version is the release version of appit's binaries. Release builds
// set it through the linker (scripts/release.sh):
//
//	go build -ldflags "-X github.com/appit-platform/appit/internal/version.Version=v0.2.0"
package version

import "runtime/debug"

// LinkerFlag is the symbol release builds set with -ldflags -X.
const LinkerFlag = "github.com/appit-platform/appit/internal/version.Version"

// Version is "dev" unless the linker set it.
var Version = "dev"

// String returns Version. A development build adds its Git revision when
// the Go toolchain recorded one, e.g. "dev (3f2a9c1e7b4d, modified)".
func String() string {
	if Version != "dev" {
		return Version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return Version
	}
	var revision, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}
	if revision == "" {
		return Version
	}
	if len(revision) > 12 {
		revision = revision[:12]
	}
	if modified == "true" {
		return Version + " (" + revision + ", modified)"
	}
	return Version + " (" + revision + ")"
}
