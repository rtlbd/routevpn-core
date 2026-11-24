// Package buildinfo exposes version metadata stamped into binaries at build
// time via -ldflags, with a fallback to the VCS information embedded by the Go
// toolchain.
package buildinfo

import (
	"runtime"
	"runtime/debug"
)

// These variables are overridden at link time, for example:
//
//	go build -ldflags "-X github.com/routetechnologies/routevpn-core/internal/platform/buildinfo.version=v0.1.0"
var (
	version   = "dev"
	commit    = ""
	buildTime = ""
)

// Info describes the running binary.
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
	GoVersion string `json:"go_version"`
}

// Get returns the build information for the running binary.
func Get() Info {
	info := Info{
		Version:   version,
		Commit:    commit,
		BuildTime: buildTime,
		GoVersion: runtime.Version(),
	}
	if info.Commit == "" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					info.Commit = s.Value
				case "vcs.time":
					if info.BuildTime == "" {
						info.BuildTime = s.Value
					}
				}
			}
		}
	}
	if info.Commit == "" {
		info.Commit = "unknown"
	}
	if info.BuildTime == "" {
		info.BuildTime = "unknown"
	}
	return info
}
