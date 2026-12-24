// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package buildinfo

import (
	"io"

	sdkbuildinfo "github.com/eshu-hq/eshu-sdk/runtimecontract/buildinfo"
)

// PrintVersionFlag writes the application version for direct service binary
// version probes. It delegates to the SDK buildinfo package; when a sequential
// test mutated Version, the mutation is propagated for the duration of the call.
func PrintVersionFlag(args []string, stdout io.Writer, applicationName string) (bool, error) {
	if Version == sdkbuildinfo.Version {
		return sdkbuildinfo.PrintVersionFlag(args, stdout, applicationName)
	}
	prev := sdkbuildinfo.Version
	sdkbuildinfo.Version = Version
	defer func() { sdkbuildinfo.Version = prev }()
	return sdkbuildinfo.PrintVersionFlag(args, stdout, applicationName)
}
