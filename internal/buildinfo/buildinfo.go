// Package buildinfo reports the release and embedded build provenance of poste.
package buildinfo

import (
	"cmp"
	gobuildinfo "debug/buildinfo"
	"fmt"
	"runtime/debug"
)

// Version is the semantic version of this release. A release tag vX.Y.Z
// must match it; the release workflow checks.
const Version = "0.15.4"

// Module is poste's Go module path; checkouts and binaries from before it
// moved to GitHub name the module plain "poste".
const Module = "github.com/hacke-rc/poste"

// IsModule reports whether path names poste's module, old name included.
func IsModule(path string) bool { return path == Module || path == "poste" }

// Info describes a build. Missing metadata remains empty; Dirty is true only
// when the embedded metadata explicitly records local modifications.
type Info struct {
	Version    string `json:"version"`
	Revision   string `json:"revision"`
	CommitTime string `json:"commit_time"`
	GoVersion  string `json:"go_version"`
	Dirty      bool   `json:"dirty"`
}

// Current returns this release's version and the running binary's build metadata.
func Current() Info {
	metadata, _ := debug.ReadBuildInfo()
	info := fromBuildInfo(metadata)
	info.Version = Version
	return info
}

// ReadBinary reads embedded metadata without executing the binary. Its Version
// is the embedded module version, not the release constant of this process.
func ReadBinary(path string) (Info, error) {
	metadata, err := gobuildinfo.ReadFile(path)
	if err != nil {
		return Info{}, fmt.Errorf("read build metadata from %q: %w", path, err)
	}
	if !IsModule(metadata.Main.Path) {
		return Info{}, fmt.Errorf("%q is not a poste binary (main module %q)", path, metadata.Main.Path)
	}
	return fromBuildInfo(metadata), nil
}

func fromBuildInfo(metadata *debug.BuildInfo) Info {
	if metadata == nil {
		return Info{}
	}
	info := Info{
		Version:   metadata.Main.Version,
		GoVersion: metadata.GoVersion,
	}
	for _, setting := range metadata.Settings {
		switch setting.Key {
		case "vcs.revision":
			info.Revision = setting.Value
		case "vcs.time":
			info.CommitTime = setting.Value
		case "vcs.modified":
			info.Dirty = setting.Value == "true"
		}
	}
	return info
}

// String renders the build identity, retaining the full revision when known.
func (info Info) String() string {
	version := cmp.Or(info.Version, "unknown")
	revision := cmp.Or(info.Revision, "unknown")
	goVersion := cmp.Or(info.GoVersion, "Go version unknown")
	details := ""
	if info.Dirty {
		details += "; dirty"
	}
	if info.CommitTime != "" {
		details += "; commit " + info.CommitTime
	}
	return fmt.Sprintf("poste %s (revision %s%s; %s)", version, revision, details, goVersion)
}
