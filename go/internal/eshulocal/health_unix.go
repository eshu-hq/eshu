// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !windows

package eshulocal

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const localProbeTimeout = 250 * time.Millisecond

var (
	pgCtlLookPath = exec.LookPath
	pgCtlRunner   = runPgCtlCommand
)

// DefaultReclaimDeps returns the production reclaim probes for Unix hosts.
func DefaultReclaimDeps() ReclaimDeps {
	return ReclaimDeps{
		PIDAlive:      ProcessAlive,
		SocketHealthy: SocketHealthy,
		StopPostgres:  StopEmbeddedPostgres,
	}
}

// ProcessAlive reports whether the target PID still appears to exist.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}

// SocketHealthy reports whether a Postgres endpoint accepts connections.
//
// Endpoints recorded since the upstream v2 migration are TCP URLs of the form
// "tcp://127.0.0.1:<port>" and dial the "tcp" network. Anything else is a
// legacy Unix socket path (pre-migration owner records and the graph daemon's
// record.SocketPath, which never moved to TCP) and dials "unix". Absolute
// Unix paths can never collide with the "tcp://" prefix, so no SplitHostPort
// fallback is needed.
func SocketHealthy(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	if strings.HasPrefix(endpoint, "tcp://") {
		conn, err := net.DialTimeout("tcp", strings.TrimPrefix(endpoint, "tcp://"), localProbeTimeout)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}
	conn, err := net.DialTimeout("unix", endpoint, localProbeTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// StopEmbeddedPostgres requests a fast shutdown for the embedded Postgres instance.
func StopEmbeddedPostgres(dataDir string) error {
	if dataDir == "" {
		return fmt.Errorf("postgres data directory is required")
	}

	pgCtlPath, err := resolveOrphanPgCtl(dataDir)
	if err != nil {
		return err
	}
	if err := pgCtlRunner(pgCtlPath, "-D", dataDir, "stop", "-m", "fast"); err != nil {
		return fmt.Errorf("run pg_ctl fast stop: %w", err)
	}
	return nil
}

// resolveOrphanPgCtl finds pg_ctl for an ownerless data directory: the legacy
// <PostgresDir>/binaries checkout first (downgrade-safe), then the upstream v2
// download cache, then PATH.
func resolveOrphanPgCtl(dataDir string) (string, error) {
	legacy := derivedPgCtlPath(dataDir)
	if _, err := os.Stat(legacy); err == nil {
		return legacy, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat embedded pg_ctl: %w", err)
	}
	if cached, ok := findV2CachedPgCtl(dataDir); ok {
		return cached, nil
	}
	pgCtlPath, err := pgCtlLookPath("pg_ctl")
	if err != nil {
		return "", fmt.Errorf("find pg_ctl: %w", err)
	}
	return pgCtlPath, nil
}

// findV2CachedPgCtl locates pg_ctl inside the upstream v2 download cache for a
// standard BuildLayout data directory (<layoutRoot>/postgres/data). The cache
// shape is <layoutRoot>/cache/embedded-postgres/<entry>/<asset>/bin/pg_ctl,
// where asset directories look like postgresql-16.15.1-<target>. A candidate
// counts only with a sibling .complete marker in the entry directory and an
// asset whose major version matches <dataDir>/PG_VERSION. Data directories
// under a custom CacheDir override do not resolve here and fall back to PATH;
// see the README.
func findV2CachedPgCtl(dataDir string) (string, bool) {
	cleanDataDir := filepath.Clean(dataDir)
	layoutRoot := filepath.Dir(filepath.Dir(cleanDataDir))
	matches, err := filepath.Glob(filepath.Join(layoutRoot, "cache", "embedded-postgres", "*", "*", "bin", "pg_ctl"))
	if err != nil {
		return "", false
	}
	sort.Strings(matches)
	var major string
	if version, err := os.ReadFile(filepath.Join(cleanDataDir, "PG_VERSION")); err == nil { // #nosec G304 -- path is program-constructed from the embedded-postgres data directory
		major = strings.TrimSpace(string(version))
	}
	for _, match := range matches {
		assetDir := filepath.Dir(filepath.Dir(match))
		entryDir := filepath.Dir(assetDir)
		if _, err := os.Stat(filepath.Join(entryDir, ".complete")); err != nil {
			continue
		}
		if major != "" && !strings.HasPrefix(filepath.Base(assetDir), "postgresql-"+major+".") {
			continue
		}
		return match, true
	}
	return "", false
}

func derivedPgCtlPath(dataDir string) string {
	return filepath.Join(filepath.Dir(dataDir), "binaries", "bin", "pg_ctl")
}

func runPgCtlCommand(binary string, args ...string) error {
	cmd := exec.Command(binary, args...) // #nosec G204 -- binary is pg_ctl resolved from the embedded-postgres binaries dir or PATH; args are program-constructed
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, string(output))
	}
	return nil
}
