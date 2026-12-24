// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package buildinfo

import sdkbuildinfo "github.com/eshu-hq/eshu-sdk/runtimecontract/buildinfo"

// Version is injected at build time via ldflags. Source builds default to dev.
var Version = "dev"

func init() {
	syncBuildVersion(&Version, &sdkbuildinfo.Version)
}

// syncBuildVersion reconciles the core and SDK Version variables at init
// (single-threaded) so either -ldflags -X stamp reaches both readers.
func syncBuildVersion(coreVersion, sdkVersion *string) {
	if *coreVersion != "dev" && *sdkVersion == "dev" {
		*sdkVersion = *coreVersion
	} else if *coreVersion == "dev" && *sdkVersion != "dev" {
		*coreVersion = *sdkVersion
	}
}

// AppVersion returns the normalized application version used by runtime and API
// surfaces. It delegates to the SDK buildinfo package; when a sequential test
// mutated Version, the mutation is propagated for the duration of the call.
func AppVersion() string {
	if Version == sdkbuildinfo.Version {
		return sdkbuildinfo.AppVersion()
	}
	prev := sdkbuildinfo.Version
	sdkbuildinfo.Version = Version
	defer func() { sdkbuildinfo.Version = prev }()
	return sdkbuildinfo.AppVersion()
}
