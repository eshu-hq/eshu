// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/cli/graphinstall"
	"github.com/eshu-hq/eshu/go/internal/cli/procexec"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

func startProcessLocalNornicDB(ctx context.Context, layout eshulocal.Layout) (*ManagedGraph, error) {
	binaryPath, err := ResolveGraphBinary()
	if err != nil {
		return nil, err
	}
	version, err := readLocalGraphVersion(binaryPath)
	if err != nil {
		return nil, err
	}

	boltPort, err := reserveLocalGraphPort()
	if err != nil {
		return nil, err
	}
	httpPort, err := reserveLocalGraphPort()
	if err != nil {
		return nil, err
	}

	dataDir := filepath.Join(layout.GraphDir, "nornicdb")
	logPath := filepath.Join(layout.LogsDir, "graph-nornicdb.log")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create graph data directory: %w", err)
	}
	if err := os.MkdirAll(layout.LogsDir, 0o700); err != nil {
		return nil, fmt.Errorf("create graph logs directory: %w", err)
	}
	credentials, err := loadOrCreateLocalGraphCredentials(filepath.Join(dataDir, "eshu-credentials.json"))
	if err != nil {
		return nil, err
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) // #nosec G304 -- logPath is derived from program-managed layout.LogsDir, not user input
	if err != nil {
		return nil, fmt.Errorf("open graph log file: %w", err)
	}

	args := []string{
		"serve",
		"--headless",
		"--mcp-enabled=false",
		"--address=" + localNornicDBBindAddress,
		fmt.Sprintf("--bolt-port=%d", boltPort),
		fmt.Sprintf("--http-port=%d", httpPort),
		"--data-dir=" + dataDir,
	}
	cmd := exec.Command(binaryPath, args...) // #nosec G204 -- binaryPath is resolved via ResolveGraphBinary from PATH/env; args are program-constructed constants and formatted port numbers
	cmd.Args = append([]string{binaryPath}, args...)
	cmd.Env = procexec.MergeEnvironment(procexec.Environ(), map[string]string{
		"NORNICDB_ADDRESS":          localNornicDBBindAddress,
		"NORNICDB_BOLT_PORT":        fmt.Sprintf("%d", boltPort),
		"NORNICDB_HTTP_PORT":        fmt.Sprintf("%d", httpPort),
		"NORNICDB_DATA_DIR":         dataDir,
		"NORNICDB_MCP_ENABLED":      "false",
		"NORNICDB_HEADLESS":         "true",
		"NORNICDB_AUTH":             credentials.Username + "/" + credentials.Password,
		"NORNICDB_DEFAULT_DATABASE": GraphDatabaseName,
	})
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start nornicdb: %w", err)
	}

	graph := &ManagedGraph{
		Backend:    querycontract.GraphBackendNornicDB,
		Version:    version,
		BinaryPath: binaryPath,
		Address:    localNornicDBBindAddress,
		BoltPort:   boltPort,
		HTTPPort:   httpPort,
		DataDir:    dataDir,
		LogPath:    logPath,
		Username:   credentials.Username,
		Password:   credentials.Password,
		PID:        cmd.Process.Pid,
		Cmd:        cmd,
		logFile:    logFile,
	}
	if err := waitForManagedLocalGraph(ctx, graph, localGraphStartupTimeout); err != nil {
		_ = StopManagedGraph(graph, GraphShutdownTimeout)
		return nil, err
	}
	return graph, nil
}

// ResolveGraphBinary finds the NornicDB executable to run: ESHU_NORNICDB_BINARY
// first, then Eshu's managed install, then PATH. Every candidate must answer
// `version` before it is accepted, so a stale or wrong binary fails here rather
// than at startup.
func ResolveGraphBinary() (string, error) {
	if raw := strings.TrimSpace(os.Getenv("ESHU_NORNICDB_BINARY")); raw != "" {
		if _, err := ReadGraphVersion(raw); err != nil {
			return "", fmt.Errorf("verify nornicdb binary %q: %w", raw, err)
		}
		return raw, nil
	}
	if binaryPath, err := graphinstall.ManagedBinaryIfPresent(ReadGraphVersion); err == nil {
		return binaryPath, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	var verifyErrs []error
	for _, name := range []string{"nornicdb-headless", "nornicdb"} {
		binaryPath, err := localGraphLookPath(name)
		if err == nil {
			if _, err := ReadGraphVersion(binaryPath); err != nil {
				verifyErrs = append(verifyErrs, fmt.Errorf("%s at %q: %w", name, binaryPath, err))
				continue
			}
			return binaryPath, nil
		}
	}
	if len(verifyErrs) > 0 {
		return "", fmt.Errorf("resolve nornicdb binary: discovered candidate binaries but none passed version verification: %v", verifyErrs)
	}
	return "", fmt.Errorf("resolve nornicdb binary: set ESHU_NORNICDB_BINARY or place nornicdb-headless in PATH")
}

func readLocalGraphVersion(binaryPath string) (string, error) {
	output, err := exec.Command(binaryPath, "version").Output() // #nosec G702 -- binaryPath is resolved via ResolveGraphBinary from PATH/ESHU_NORNICDB_BINARY; "version" is a fixed literal arg
	if err != nil {
		return "", fmt.Errorf("read nornicdb version: %w", err)
	}
	return parseNornicDBVersionOutput(string(output))
}

func parseNornicDBVersionOutput(output string) (string, error) {
	version := strings.TrimSpace(output)
	if version == "" {
		return "", fmt.Errorf("empty output")
	}
	const prefix = "NornicDB "
	if !strings.HasPrefix(version, prefix) {
		return "", fmt.Errorf("unexpected output %q", version)
	}
	version = strings.TrimSpace(strings.TrimPrefix(version, prefix))
	if version == "" {
		return "", fmt.Errorf("missing version in output %q", output)
	}
	return version, nil
}
