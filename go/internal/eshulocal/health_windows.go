// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build windows

package eshulocal

import (
	"fmt"
	"net"
	"strings"
	"time"
)

const localProbeTimeout = 250 * time.Millisecond

// DefaultReclaimDeps returns placeholder reclaim probes for Windows hosts.
func DefaultReclaimDeps() ReclaimDeps {
	return ReclaimDeps{
		PIDAlive:      ProcessAlive,
		SocketHealthy: SocketHealthy,
		StopPostgres:  StopEmbeddedPostgres,
	}
}

// ProcessAlive is not yet implemented on Windows.
func ProcessAlive(pid int) bool {
	return false
}

// SocketHealthy dials TCP endpoints recorded since the upstream v2 migration
// ("tcp://..."). Legacy Unix socket paths never resolve on Windows.
func SocketHealthy(endpoint string) bool {
	if !strings.HasPrefix(endpoint, "tcp://") {
		return false
	}
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(endpoint, "tcp://"), localProbeTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// StopEmbeddedPostgres is not yet implemented on Windows.
func StopEmbeddedPostgres(dataDir string) error {
	return fmt.Errorf("embedded postgres stop is not implemented on windows")
}
