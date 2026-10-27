package main

import "runtime/debug"

// version is set at build time with -ldflags "-X main.version=1.2.0" for
// releases.
var version = ""

// versionString describes the build: its release version, or the module
// version Go stamps from version control (a pseudo-version naming the
// commit, +dirty when the tree had changes), or the commit itself.
func versionString() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		if version == "" {
			return "unknown"
		}
		return version
	}
	v := version
	if v == "" && info.Main.Version != "" && info.Main.Version != "(devel)" {
		v = info.Main.Version
	}
	if v == "" {
		v = "unknown"
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				v = "commit " + s.Value
			}
		}
	}
	return v + " (" + info.GoVersion + ")"
}
