// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package buildinfo

import (
	"runtime/debug"
	"strings"

	sdkbuildinfo "github.com/eshu-hq/eshu-sdk/runtimecontract/buildinfo"
)

// Version is injected at build time via ldflags. Source builds default to dev.
var Version = "dev"

func init() {
	syncBuildVersion(&Version, &sdkbuildinfo.Version)
}

// syncBuildVersion reconciles the core and SDK Version variables at init
// (single-threaded) so either -ldflags -X stamp reaches both readers. The
// core stamp wins when both are stamped differently, so init never exits
// with the two vars disagreeing.
func syncBuildVersion(coreVersion, sdkVersion *string) {
	if *coreVersion != "dev" {
		*sdkVersion = *coreVersion
	} else if *sdkVersion != "dev" {
		*coreVersion = *sdkVersion
	}
}

// AppVersion returns the normalized application version used by runtime and
// API surfaces. It delegates to the SDK accessor when both Version vars
// agree (the state init guarantees); a post-init test mutation is normalized
// read-only so concurrent readers never observe a borrowed SDK var.
func AppVersion() string {
	if Version == sdkbuildinfo.Version {
		return sdkbuildinfo.AppVersion()
	}
	info, ok := debug.ReadBuildInfo()
	return normalizeAppVersion(Version, info, ok)
}

// normalizeAppVersion mirrors the runtimecontract/buildinfo precedence
// exactly: a linker-injected version wins; otherwise a module-aware Go
// install reports the main module version embedded in build info.
func normalizeAppVersion(rawVersion string, info *debug.BuildInfo, ok bool) string {
	version := strings.TrimSpace(rawVersion)
	if version != "" && version != "dev" {
		return version
	}
	if version == "dev" && ok && info != nil {
		moduleVersion := strings.TrimSpace(info.Main.Version)
		if moduleVersion != "" && moduleVersion != "(devel)" {
			return moduleVersion
		}
	}
	if version == "" {
		return "dev"
	}
	return version
}
