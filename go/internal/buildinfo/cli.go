// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package buildinfo

import (
	"fmt"
	"io"
	"strings"

	sdkbuildinfo "github.com/eshu-hq/eshu-sdk/runtimecontract/buildinfo"
)

// PrintVersionFlag writes the application version for direct service binary
// version probes. It delegates to the SDK helper when both Version vars
// agree (the state init guarantees); a post-init test mutation is served
// read-only so concurrent readers never observe a borrowed SDK var.
func PrintVersionFlag(args []string, stdout io.Writer, applicationName string) (bool, error) {
	if Version == sdkbuildinfo.Version {
		return sdkbuildinfo.PrintVersionFlag(args, stdout, applicationName)
	}
	if len(args) != 1 {
		return false, nil
	}
	switch args[0] {
	case "--version", "-v":
	default:
		return false, nil
	}

	name := strings.TrimSpace(applicationName)
	if name == "" {
		name = "eshu"
	}
	_, err := fmt.Fprintf(stdout, "%s %s\n", name, AppVersion())
	return true, err
}
