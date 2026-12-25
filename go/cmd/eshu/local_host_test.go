// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/cli/localsupervisor"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
	"github.com/spf13/cobra"
)

func resetLocalHostCobraFlags(t *testing.T, subcommandPath ...string) {
	t.Helper()
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		rootCmd.SetIn(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		cmd, _, err := rootCmd.Find(subcommandPath)
		if err == nil && cmd != nil {
			if flag := cmd.Flags().Lookup("protocol"); flag != nil {
				_ = flag.Value.Set(flag.DefValue)
				flag.Changed = false
			}
			if flag := cmd.Flags().Lookup("profile"); flag != nil {
				_ = flag.Value.Set(flag.DefValue)
				flag.Changed = false
			}
		}
	})
}

func TestLocalHostHandshakeCommand(t *testing.T) {
	lockCommandTree(t)
	resetLocalHostCobraFlags(t, "local-host", "handshake")

	t.Run("accepts local-host/v1 and prints compact JSON line", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rootCmd.SetOut(&stdout)
		rootCmd.SetErr(&stderr)
		rootCmd.SetArgs([]string{"local-host", "handshake", "--protocol", "local-host/v1"})
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v, want nil", err)
		}
		want := `{"protocol":"local-host/v1","version":1,"commands":["handshake","session","bootstrap-index"]}` + "\n"
		if stdout.String() != want {
			t.Fatalf("stdout = %q, want %q", stdout.String(), want)
		}
	})

	t.Run("rejects unknown protocol cleanly", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rootCmd.SetOut(&stdout)
		rootCmd.SetErr(&stderr)
		rootCmd.SetArgs([]string{"local-host", "handshake", "--protocol", "local-host/v99"})
		err := rootCmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "unsupported local-host protocol") {
			t.Fatalf("Execute() error = %v, want unsupported protocol error", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty on protocol error", stdout.String())
		}
	})
}

func TestLocalHostSessionCommandWiring(t *testing.T) {
	lockCommandTree(t)
	resetLocalHostCobraFlags(t, "local-host", "session")

	origBuildLayout := localsupervisor.BuildLayout
	origReadOwnerRecord := localsupervisor.ReadOwnerRecord
	origProcessAlive := localsupervisor.ProcessAlive
	origSocketHealthy := localsupervisor.SocketHealthy
	origGraphHealthy := localsupervisor.GraphHealthy
	origStartChild := localsupervisor.StartChildProcess
	t.Cleanup(func() {
		localsupervisor.BuildLayout = origBuildLayout
		localsupervisor.ReadOwnerRecord = origReadOwnerRecord
		localsupervisor.ProcessAlive = origProcessAlive
		localsupervisor.SocketHealthy = origSocketHealthy
		localsupervisor.GraphHealthy = origGraphHealthy
		localsupervisor.StartChildProcess = origStartChild
	})

	layout := eshulocal.Layout{
		WorkspaceRoot:   "/workspace/cli-session",
		WorkspaceID:     "ws-cli-session",
		OwnerRecordPath: "/workspace/cli-session/owner.json",
		LogsDir:         t.TempDir(),
	}
	localsupervisor.BuildLayout = func(root string) (eshulocal.Layout, error) {
		if root != "/workspace/cli-session" {
			t.Fatalf("workspace root = %q, want /workspace/cli-session", root)
		}
		return layout, nil
	}
	localsupervisor.ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) {
		return eshulocal.OwnerRecord{
			PID:                6060,
			WorkspaceID:        layout.WorkspaceID,
			PostgresPort:       15450,
			PostgresSocketPath: "/tmp/.s.PGSQL.15450",
			Profile:            string(querycontract.ProfileLocalAuthoritative),
			GraphBackend:       string(querycontract.GraphBackendNeo4j),
			GraphPassword:      "secret-never-on-stdout",
		}, nil
	}
	localsupervisor.ProcessAlive = func(pid int) bool { return pid == 6060 }
	localsupervisor.SocketHealthy = func(string) bool { return true }
	localsupervisor.GraphHealthy = func(eshulocal.OwnerRecord) bool { return true }

	localsupervisor.StartChildProcess = func(name string, args []string, env []string) (*exec.Cmd, error) {
		if name != "eshu-api" {
			t.Fatalf("StartChildProcess name = %q, want eshu-api", name)
		}
		var addr string
		for _, arg := range args {
			if strings.HasPrefix(arg, "-addr=") {
				addr = strings.TrimPrefix(arg, "-addr=")
			}
		}
		if addr == "" {
			t.Fatalf("missing -addr flag in args %v", args)
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, err
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		srv := &http.Server{Handler: mux}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		return &exec.Cmd{}, nil
	}

	var stdout, stderr bytes.Buffer
	rootCmd.SetIn(strings.NewReader(""))
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{
		"local-host", "session",
		"--protocol", "local-host/v1",
		"--profile", "local_authoritative",
		"/workspace/cli-session",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v, want nil", err)
	}

	var discovery localsupervisor.SessionDiscoveryRecord
	if err := json.Unmarshal(stdout.Bytes(), &discovery); err != nil {
		t.Fatalf("json.Unmarshal(stdout) error = %v: %q", err, stdout.String())
	}
	if discovery.Protocol != "local-host/v1" || discovery.Version != 1 || !discovery.Attached ||
		discovery.WorkspaceRoot != layout.WorkspaceRoot || discovery.WorkspaceID != layout.WorkspaceID ||
		!strings.HasPrefix(discovery.APIURL, "http://127.0.0.1:") ||
		discovery.Profile != "local_authoritative" || discovery.GraphBackend != "neo4j" {
		t.Fatalf("discovery = %+v, unexpected fields", discovery)
	}
	if strings.Contains(strings.ToLower(stdout.String()), "secret") ||
		strings.Contains(strings.ToLower(stdout.String()), "postgres") ||
		strings.Contains(strings.ToLower(stdout.String()), "password") {
		t.Fatalf("stdout leaked sensitive material: %q", stdout.String())
	}
}

func TestLocalHostBootstrapIndexCommandWiringAndExitCode(t *testing.T) {
	lockCommandTree(t)
	resetLocalHostCobraFlags(t, "local-host", "bootstrap-index")

	origBuildLayout := localsupervisor.BuildLayout
	origReadOwnerRecord := localsupervisor.ReadOwnerRecord
	origProcessAlive := localsupervisor.ProcessAlive
	origSocketHealthy := localsupervisor.SocketHealthy
	origGraphHealthy := localsupervisor.GraphHealthy
	t.Cleanup(func() {
		localsupervisor.BuildLayout = origBuildLayout
		localsupervisor.ReadOwnerRecord = origReadOwnerRecord
		localsupervisor.ProcessAlive = origProcessAlive
		localsupervisor.SocketHealthy = origSocketHealthy
		localsupervisor.GraphHealthy = origGraphHealthy
	})

	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "eshu-bootstrap-index")
	script := "#!/bin/sh\nprintf 'forwarded:%s|dsn:%s\\n' \"$*\" \"$ESHU_POSTGRES_DSN\"\nprintf 'err-out\\n' >&2\nexit 11\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatalf("WriteFile(fakeBin) error = %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	layout := eshulocal.Layout{
		WorkspaceRoot:   "/workspace/bs",
		WorkspaceID:     "ws-bs",
		OwnerRecordPath: "/workspace/bs/owner.json",
		LogsDir:         t.TempDir(),
	}
	localsupervisor.BuildLayout = func(root string) (eshulocal.Layout, error) {
		if root != "/workspace/bs" {
			t.Fatalf("workspace root = %q, want /workspace/bs", root)
		}
		return layout, nil
	}
	localsupervisor.ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) {
		return eshulocal.OwnerRecord{
			PID:                7070,
			WorkspaceID:        layout.WorkspaceID,
			PostgresPort:       15451,
			PostgresSocketPath: "/tmp/.s.PGSQL.15451",
			Profile:            string(querycontract.ProfileLocalAuthoritative),
			GraphBackend:       string(querycontract.GraphBackendNeo4j),
		}, nil
	}
	localsupervisor.ProcessAlive = func(pid int) bool { return pid == 7070 }
	localsupervisor.SocketHealthy = func(string) bool { return true }
	localsupervisor.GraphHealthy = func(eshulocal.OwnerRecord) bool { return true }

	var stdout, stderr bytes.Buffer
	rootCmd.SetIn(io.NopCloser(strings.NewReader("")))
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{
		"local-host", "bootstrap-index",
		"--protocol", "local-host/v1",
		"/workspace/bs",
		"--",
		"--path", "/workspace/bs/repo",
		"--force",
	})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want propagated exit code 11")
	}
	var coded interface{ ExitCode() int }
	if !errors.As(err, &coded) {
		t.Fatalf("Execute() error = %T (%v), want ExitCode() carrier for main.go", err, err)
	}
	if coded.ExitCode() != 11 {
		t.Fatalf("ExitCode() = %d, want 11", coded.ExitCode())
	}
	if !strings.Contains(stdout.String(), "forwarded:--path /workspace/bs/repo --force") ||
		!strings.Contains(stdout.String(), "port=15451") {
		t.Fatalf("stdout = %q, want forwarded args and owner DSN", stdout.String())
	}
	if stderr.String() != "err-out\n" {
		t.Fatalf("stderr = %q, want err-out\\n", stderr.String())
	}
}

func TestLocalHostSubcommandsStayHidden(t *testing.T) {
	lockCommandTree(t)

	localHost, _, err := rootCmd.Find([]string{"local-host"})
	if err != nil {
		t.Fatalf("rootCmd.Find(local-host) error = %v", err)
	}
	if !localHost.Hidden {
		t.Fatal("local-host.Hidden = false, want true")
	}
	subs := map[string]*cobra.Command{}
	for _, sub := range localHost.Commands() {
		subs[sub.Name()] = sub
	}
	for _, want := range []string{"watch", "mcp-stdio", "handshake", "session", "bootstrap-index"} {
		sub, ok := subs[want]
		if !ok {
			t.Errorf("local-host missing hidden subcommand %q", want)
			continue
		}
		if !sub.Hidden {
			t.Errorf("local-host %s Hidden = false, want true", want)
		}
	}
}
