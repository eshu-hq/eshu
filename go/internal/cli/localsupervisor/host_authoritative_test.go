// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

func TestRunOwnedLocalHostWithLayoutAuthoritativeStartsManagedGraph(t *testing.T) {
	t.Setenv("ESHU_QUERY_PROFILE", string(querycontract.ProfileLocalAuthoritative))

	originalPrepareWorkspace := localHostPrepareWorkspace
	originalStartEmbeddedPostgres := localHostStartEmbeddedPostgres
	originalStartManagedGraph := localHostStartManagedGraph
	originalResetAuthoritativeState := localHostResetAuthoritativeState
	originalWriteOwnerRecord := localHostWriteOwnerRecord
	originalHostname := localHostHostname
	originalStartChild := StartChildProcess
	originalWaitManagedChildren := WaitManagedChildren
	originalWaitOwnerChildren := WaitOwnerChildren
	originalApplyBootstrap := localHostApplyBootstrap
	originalApplyGraphBootstrap := localHostApplyGraphBootstrap
	originalMarkGraphSchemaApplied := localHostMarkGraphSchemaApplied
	originalExpectedProjectors := localHostContentSearchIndexExpectedProjectors
	originalStartIaCReachabilityFinalizer := localHostStartIaCReachabilityFinalizer
	t.Cleanup(func() {
		localHostPrepareWorkspace = originalPrepareWorkspace
		localHostStartEmbeddedPostgres = originalStartEmbeddedPostgres
		localHostStartManagedGraph = originalStartManagedGraph
		localHostResetAuthoritativeState = originalResetAuthoritativeState
		localHostWriteOwnerRecord = originalWriteOwnerRecord
		localHostHostname = originalHostname
		StartChildProcess = originalStartChild
		WaitManagedChildren = originalWaitManagedChildren
		WaitOwnerChildren = originalWaitOwnerChildren
		localHostApplyBootstrap = originalApplyBootstrap
		localHostApplyGraphBootstrap = originalApplyGraphBootstrap
		localHostMarkGraphSchemaApplied = originalMarkGraphSchemaApplied
		localHostContentSearchIndexExpectedProjectors = originalExpectedProjectors
		localHostStartIaCReachabilityFinalizer = originalStartIaCReachabilityFinalizer
	})

	localHostPrepareWorkspace = func(layout eshulocal.Layout) (*eshulocal.OwnerLock, error) {
		return &eshulocal.OwnerLock{}, nil
	}
	localHostResetAuthoritativeState = func(layout eshulocal.Layout) error {
		return nil
	}
	localHostStartEmbeddedPostgres = func(ctx context.Context, layout eshulocal.Layout) (*eshulocal.ManagedPostgres, error) {
		return &eshulocal.ManagedPostgres{
			DSN:        "host=127.0.0.1 port=15439 user=eshu password=change-me dbname=postgres sslmode=disable",
			Port:       15439,
			DataDir:    "/workspace/postgres/data",
			SocketDir:  "/tmp/eshu",
			SocketPath: "/tmp/eshu/.s.PGSQL.15439",
			PID:        21,
		}, nil
	}
	localHostStartManagedGraph = func(ctx context.Context, layout eshulocal.Layout, runtimeConfig RuntimeConfig) (*ManagedGraph, error) {
		if runtimeConfig.GraphBackend != querycontract.GraphBackendNeo4j {
			t.Fatalf("runtimeConfig.GraphBackend = %q, want %q", runtimeConfig.GraphBackend, querycontract.GraphBackendNeo4j)
		}
		return &ManagedGraph{
			Backend:    querycontract.GraphBackendNeo4j,
			Version:    "5.26.0",
			BinaryPath: "/tmp/neo4j",
			Address:    "127.0.0.1",
			BoltPort:   17687,
			HTTPPort:   17474,
			DataDir:    "/workspace/graph/neo4j",
			LogPath:    "/workspace/logs/graph.log",
			Username:   "neo4j",
			Password:   "workspace-secret",
			PID:        88,
			Cmd:        &exec.Cmd{},
		}, nil
	}
	localHostHostname = func() (string, error) {
		return "local-test", nil
	}
	localHostApplyBootstrap = func(ctx context.Context, dsn string) error {
		return nil
	}
	graphBootstrapped := false
	localHostApplyGraphBootstrap = func(ctx context.Context, runtimeConfig RuntimeConfig, graph *ManagedGraph) error {
		if runtimeConfig.GraphBackend != querycontract.GraphBackendNeo4j {
			t.Fatalf("graph bootstrap backend = %q, want %q", runtimeConfig.GraphBackend, querycontract.GraphBackendNeo4j)
		}
		if graph == nil || graph.BoltPort != 17687 {
			t.Fatalf("graph bootstrap managed graph = %#v, want bolt port 17687", graph)
		}
		graphBootstrapped = true
		return nil
	}
	localHostMarkGraphSchemaApplied = func(ctx context.Context, dsn string, runtimeConfig RuntimeConfig, graph *ManagedGraph) error {
		if !graphBootstrapped {
			t.Fatal("graph schema marker written before local graph schema bootstrap")
		}
		return nil
	}
	localHostContentSearchIndexExpectedProjectors = func(workspaceRoot string) (int, error) {
		if workspaceRoot != "/workspace/repo" {
			t.Fatalf("workspaceRoot = %q, want /workspace/repo", workspaceRoot)
		}
		return 2, nil
	}
	finalizerStarted := false
	localHostStartIaCReachabilityFinalizer = func(ctx context.Context, out io.Writer, dsn string, expectedProjectors int) (func() error, error) {
		if expectedProjectors != 2 {
			t.Fatalf("expectedProjectors = %d, want 2", expectedProjectors)
		}
		finalizerStarted = true
		return func() error { return nil }, nil
	}
	var written eshulocal.OwnerRecord
	localHostWriteOwnerRecord = func(path string, record eshulocal.OwnerRecord) error {
		if !graphBootstrapped {
			t.Fatal("owner record written before local graph schema bootstrap")
		}
		written = record
		return nil
	}
	var started []string
	StartChildProcess = func(name string, args []string, env []string) (*exec.Cmd, error) {
		if !graphBootstrapped {
			t.Fatalf("%s started before local graph schema bootstrap", name)
		}
		started = append(started, name)
		if envValue(env, "ESHU_NEO4J_URI") != "bolt://127.0.0.1:17687" {
			t.Fatalf("ESHU_NEO4J_URI = %q, want %q", envValue(env, "ESHU_NEO4J_URI"), "bolt://127.0.0.1:17687")
		}
		if name == "eshu-reducer" && envValue(env, "ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS") != "2" {
			t.Fatalf("ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS = %q, want 2", envValue(env, "ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS"))
		}
		return &exec.Cmd{}, nil
	}
	WaitManagedChildren = func(ctx context.Context, children []Child, allowCleanExit string) error {
		return nil
	}
	WaitOwnerChildren = func(ctx context.Context, children []Child, allowedCleanExits map[string]struct{}) error {
		return nil
	}

	err := RunOwnedHostWithLayout(context.Background(), io.Discard, eshulocal.Layout{
		WorkspaceID:     "workspace-id",
		WorkspaceRoot:   "/workspace/repo",
		OwnerRecordPath: "/workspace/owner.json",
		CacheDir:        "/workspace/cache",
		LogsDir:         "/workspace/logs",
		GraphDir:        "/workspace/graph",
	}, ModeWatch)
	if err != nil {
		t.Fatalf("RunOwnedHostWithLayout() error = %v, want nil", err)
	}
	if written.GraphPID != 88 {
		t.Fatalf("written.GraphPID = %d, want %d", written.GraphPID, 88)
	}
	if written.GraphBackend != string(querycontract.GraphBackendNeo4j) {
		t.Fatalf("written.GraphBackend = %q, want %q", written.GraphBackend, querycontract.GraphBackendNeo4j)
	}
	if written.GraphBoltPort != 17687 {
		t.Fatalf("written.GraphBoltPort = %d, want %d", written.GraphBoltPort, 17687)
	}
	if written.GraphHTTPPort != 17474 {
		t.Fatalf("written.GraphHTTPPort = %d, want %d", written.GraphHTTPPort, 17474)
	}
	if written.GraphVersion != "5.26.0" {
		t.Fatalf("written.GraphVersion = %q, want %q", written.GraphVersion, "5.26.0")
	}
	if written.GraphUsername != "neo4j" {
		t.Fatalf("written.GraphUsername = %q, want %q", written.GraphUsername, "neo4j")
	}
	if written.GraphPassword != "workspace-secret" {
		t.Fatalf("written.GraphPassword = %q, want %q", written.GraphPassword, "workspace-secret")
	}
	if got, want := started, []string{"eshu-reducer", "eshu-ingester"}; !slices.Equal(got, want) {
		t.Fatalf("started children = %#v, want %#v", got, want)
	}
	if !finalizerStarted {
		t.Fatal("IaC reachability finalizer was not started for local authoritative owner")
	}
}

func TestRunOwnedLocalHostWithLayoutAuthoritativeResetsStateBeforePostgres(t *testing.T) {
	t.Setenv("ESHU_QUERY_PROFILE", string(querycontract.ProfileLocalAuthoritative))

	originalPrepareWorkspace := localHostPrepareWorkspace
	originalResetAuthoritativeState := localHostResetAuthoritativeState
	originalStartEmbeddedPostgres := localHostStartEmbeddedPostgres
	originalStartManagedGraph := localHostStartManagedGraph
	originalWriteOwnerRecord := localHostWriteOwnerRecord
	originalHostname := localHostHostname
	originalStartChild := StartChildProcess
	originalWaitOwnerChildren := WaitOwnerChildren
	originalApplyBootstrap := localHostApplyBootstrap
	originalApplyGraphBootstrap := localHostApplyGraphBootstrap
	originalMarkGraphSchemaApplied := localHostMarkGraphSchemaApplied
	originalExpectedProjectors := localHostContentSearchIndexExpectedProjectors
	originalStartIaCReachabilityFinalizer := localHostStartIaCReachabilityFinalizer
	t.Cleanup(func() {
		localHostPrepareWorkspace = originalPrepareWorkspace
		localHostResetAuthoritativeState = originalResetAuthoritativeState
		localHostStartEmbeddedPostgres = originalStartEmbeddedPostgres
		localHostStartManagedGraph = originalStartManagedGraph
		localHostWriteOwnerRecord = originalWriteOwnerRecord
		localHostHostname = originalHostname
		StartChildProcess = originalStartChild
		WaitOwnerChildren = originalWaitOwnerChildren
		localHostApplyBootstrap = originalApplyBootstrap
		localHostApplyGraphBootstrap = originalApplyGraphBootstrap
		localHostMarkGraphSchemaApplied = originalMarkGraphSchemaApplied
		localHostContentSearchIndexExpectedProjectors = originalExpectedProjectors
		localHostStartIaCReachabilityFinalizer = originalStartIaCReachabilityFinalizer
	})

	var order []string
	localHostPrepareWorkspace = func(layout eshulocal.Layout) (*eshulocal.OwnerLock, error) {
		order = append(order, "prepare")
		return &eshulocal.OwnerLock{}, nil
	}
	localHostResetAuthoritativeState = func(layout eshulocal.Layout) error {
		if layout.PostgresDir != "/workspace/postgres" {
			t.Fatalf("PostgresDir = %q, want /workspace/postgres", layout.PostgresDir)
		}
		if layout.GraphDir != "/workspace/graph" {
			t.Fatalf("GraphDir = %q, want /workspace/graph", layout.GraphDir)
		}
		order = append(order, "reset")
		return nil
	}
	localHostStartEmbeddedPostgres = func(ctx context.Context, layout eshulocal.Layout) (*eshulocal.ManagedPostgres, error) {
		order = append(order, "postgres")
		return &eshulocal.ManagedPostgres{
			DSN:        "host=127.0.0.1 port=15439 user=eshu password=change-me dbname=postgres sslmode=disable",
			Port:       15439,
			DataDir:    "/workspace/postgres/data",
			SocketDir:  "/tmp/eshu",
			SocketPath: "/tmp/eshu/.s.PGSQL.15439",
			PID:        21,
		}, nil
	}
	localHostApplyBootstrap = func(ctx context.Context, dsn string) error { return nil }
	localHostStartManagedGraph = func(ctx context.Context, layout eshulocal.Layout, runtimeConfig RuntimeConfig) (*ManagedGraph, error) {
		order = append(order, "graph")
		return &ManagedGraph{
			Backend:  querycontract.GraphBackendNeo4j,
			Address:  "127.0.0.1",
			BoltPort: 17687,
			HTTPPort: 17474,
			PID:      88,
		}, nil
	}
	localHostApplyGraphBootstrap = func(ctx context.Context, runtimeConfig RuntimeConfig, graph *ManagedGraph) error {
		return nil
	}
	localHostMarkGraphSchemaApplied = func(ctx context.Context, dsn string, runtimeConfig RuntimeConfig, graph *ManagedGraph) error {
		order = append(order, "marker")
		return nil
	}
	localHostHostname = func() (string, error) { return "local-test", nil }
	localHostWriteOwnerRecord = func(path string, record eshulocal.OwnerRecord) error { return nil }
	localHostContentSearchIndexExpectedProjectors = func(workspaceRoot string) (int, error) { return 1, nil }
	localHostStartIaCReachabilityFinalizer = func(ctx context.Context, out io.Writer, dsn string, expectedProjectors int) (func() error, error) {
		return func() error { return nil }, nil
	}
	StartChildProcess = func(name string, args []string, env []string) (*exec.Cmd, error) {
		return &exec.Cmd{}, nil
	}
	WaitOwnerChildren = func(ctx context.Context, children []Child, allowedCleanExits map[string]struct{}) error {
		return nil
	}

	err := RunOwnedHostWithLayout(context.Background(), io.Discard, eshulocal.Layout{
		WorkspaceID:     "workspace-id",
		WorkspaceRoot:   "/workspace/repo",
		OwnerRecordPath: "/workspace/owner.json",
		PostgresDir:     "/workspace/postgres",
		CacheDir:        "/workspace/cache",
		LogsDir:         "/workspace/logs",
		GraphDir:        "/workspace/graph",
	}, ModeWatch)
	if err != nil {
		t.Fatalf("RunOwnedHostWithLayout() error = %v, want nil", err)
	}
	if got, want := order, []string{"prepare", "graph", "reset", "postgres", "marker"}; !slices.Equal(got, want) {
		t.Fatalf("order = %#v, want %#v", got, want)
	}
}

func TestRunOwnedHostWithLayoutAuthoritativeFailsClosedWithoutResettingState(t *testing.T) {
	t.Setenv("ESHU_QUERY_PROFILE", string(querycontract.ProfileLocalAuthoritative))

	root := t.TempDir()
	layout := eshulocal.Layout{
		WorkspaceID:     "workspace-id",
		WorkspaceRoot:   filepath.Join(root, "repo"),
		OwnerRecordPath: filepath.Join(root, "owner.json"),
		PostgresDir:     filepath.Join(root, "postgres"),
		GraphDir:        filepath.Join(root, "graph"),
		LogsDir:         filepath.Join(root, "logs"),
		CacheDir:        filepath.Join(root, "cache"),
	}
	sentinel := filepath.Join(layout.PostgresDir, "data", "PG_VERSION")
	if err := os.MkdirAll(filepath.Dir(sentinel), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", sentinel, err)
	}
	if err := os.WriteFile(sentinel, []byte("18\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", sentinel, err)
	}

	originalPrepareWorkspace := localHostPrepareWorkspace
	originalStartEmbeddedPostgres := localHostStartEmbeddedPostgres
	t.Cleanup(func() {
		localHostPrepareWorkspace = originalPrepareWorkspace
		localHostStartEmbeddedPostgres = originalStartEmbeddedPostgres
	})
	localHostPrepareWorkspace = func(eshulocal.Layout) (*eshulocal.OwnerLock, error) {
		return &eshulocal.OwnerLock{}, nil
	}
	localHostStartEmbeddedPostgres = func(context.Context, eshulocal.Layout) (*eshulocal.ManagedPostgres, error) {
		t.Fatal("embedded postgres must not start when managed local graph startup fails closed")
		return nil, nil
	}

	err := RunOwnedHostWithLayout(context.Background(), io.Discard, layout, ModeWatch)
	if err == nil {
		t.Fatal("RunOwnedHostWithLayout() error = nil, want managed local graph unsupported error")
	}
	if _, statErr := os.Stat(sentinel); statErr != nil {
		t.Fatalf("expected %q to survive failed authoritative start, got stat error: %v", sentinel, statErr)
	}
}

func TestResetLocalAuthoritativeStatePreservesPostgresBinariesAndLogs(t *testing.T) {
	root := t.TempDir()
	layout := eshulocal.Layout{
		PostgresDir: filepath.Join(root, "postgres"),
		GraphDir:    filepath.Join(root, "graph"),
		LogsDir:     filepath.Join(root, "logs"),
		CacheDir:    filepath.Join(root, "cache"),
	}
	for _, path := range []string{
		filepath.Join(layout.PostgresDir, "data", "PG_VERSION"),
		filepath.Join(layout.PostgresDir, "runtime", "postmaster.pid"),
		filepath.Join(layout.PostgresDir, "binaries", "bin", "pg_ctl"),
		filepath.Join(layout.LogsDir, "graph.log"),
		filepath.Join(layout.CacheDir, "repos", ".eshu-fixture-manifest"),
		filepath.Join(layout.CacheDir, "embedded-postgres", "postgresql-18.6.1-linux-arm64", ".complete"),
		filepath.Join(layout.CacheDir, "embedded-postgres", "postgresql-18.6.1-linux-arm64", "postgresql-18.6.1-linux-arm64", "bin", "pg_ctl"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("MkdirAll() error = %v", err)
		}
		if err := os.WriteFile(path, []byte("state"), 0o600); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
	}

	if err := resetLocalAuthoritativeState(layout); err != nil {
		t.Fatalf("resetLocalAuthoritativeState() error = %v, want nil", err)
	}

	for _, path := range []string{
		filepath.Join(layout.PostgresDir, "data"),
		filepath.Join(layout.PostgresDir, "runtime"),
		filepath.Join(layout.CacheDir, "repos"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("Stat(%q) error = %v, want not exist", path, err)
		}
	}
	for _, path := range []string{
		filepath.Join(layout.PostgresDir, "binaries", "bin", "pg_ctl"),
		filepath.Join(layout.LogsDir, "graph.log"),
		filepath.Join(layout.CacheDir, "embedded-postgres", "postgresql-18.6.1-linux-arm64", ".complete"),
		filepath.Join(layout.CacheDir, "embedded-postgres", "postgresql-18.6.1-linux-arm64", "postgresql-18.6.1-linux-arm64", "bin", "pg_ctl"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("Stat(%q) error = %v, want preserved", path, err)
		}
	}
}

func TestRunOwnedHostWithLayoutClosesManagedPostgresOnBootstrapFailure(t *testing.T) {
	tests := []struct {
		name              string
		profile           querycontract.QueryProfile
		bootstrapErr      error
		graphBootstrapErr error
		wantGraphShutdown bool
	}{
		{
			name:         "postgres bootstrap failure closes embedded postgres",
			profile:      querycontract.ProfileLocalLightweight,
			bootstrapErr: errors.New("apply local postgres bootstrap: migration 515 failed"),
		},
		{
			name:              "authoritative postgres bootstrap failure stops managed graph and closes embedded postgres",
			profile:           querycontract.ProfileLocalAuthoritative,
			bootstrapErr:      errors.New("apply local postgres bootstrap: migration 515 failed"),
			wantGraphShutdown: true,
		},
		{
			name:              "graph bootstrap failure stops graph and closes embedded postgres",
			profile:           querycontract.ProfileLocalAuthoritative,
			graphBootstrapErr: errors.New("apply graph schema failed"),
			wantGraphShutdown: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ESHU_QUERY_PROFILE", string(tc.profile))

			root := t.TempDir()
			markerPath := filepath.Join(root, "pg-ctl-stop.marker")
			ctlScript := filepath.Join(root, "pg_ctl")
			scriptBody := "#!/bin/sh\nprintf '%s\\n' \"$*\" > '" + markerPath + "'\n"
			if err := os.WriteFile(ctlScript, []byte(scriptBody), 0o700); err != nil {
				t.Fatalf("WriteFile(pg_ctl) error = %v", err)
			}
			dataDir := filepath.Join(root, "postgres", "data")
			if err := os.MkdirAll(dataDir, 0o700); err != nil {
				t.Fatalf("MkdirAll(dataDir) error = %v", err)
			}

			origPrepare := localHostPrepareWorkspace
			origReset := localHostResetAuthoritativeState
			origStartPG := localHostStartEmbeddedPostgres
			origBootstrap := localHostApplyBootstrap
			origStartGraph := localHostStartManagedGraph
			origGraphBootstrap := localHostApplyGraphBootstrap
			t.Cleanup(func() {
				localHostPrepareWorkspace = origPrepare
				localHostResetAuthoritativeState = origReset
				localHostStartEmbeddedPostgres = origStartPG
				localHostApplyBootstrap = origBootstrap
				localHostStartManagedGraph = origStartGraph
				localHostApplyGraphBootstrap = origGraphBootstrap
			})

			localHostPrepareWorkspace = func(eshulocal.Layout) (*eshulocal.OwnerLock, error) {
				return &eshulocal.OwnerLock{}, nil
			}
			localHostResetAuthoritativeState = func(eshulocal.Layout) error { return nil }
			localHostStartEmbeddedPostgres = func(context.Context, eshulocal.Layout) (*eshulocal.ManagedPostgres, error) {
				return &eshulocal.ManagedPostgres{
					DSN:        "host=127.0.0.1 port=15439 user=eshu password=change-me dbname=postgres sslmode=disable",
					Port:       15439,
					DataDir:    dataDir,
					SocketPath: "tcp://127.0.0.1:15439",
					PID:        21,
					CtlPath:    ctlScript,
				}, nil
			}
			localHostApplyBootstrap = func(context.Context, string) error {
				return tc.bootstrapErr
			}

			graphStopped := false
			localHostStartManagedGraph = func(context.Context, eshulocal.Layout, RuntimeConfig) (*ManagedGraph, error) {
				return &ManagedGraph{
					Backend:  querycontract.GraphBackendNeo4j,
					Address:  "127.0.0.1",
					BoltPort: 17687,
					HTTPPort: 17474,
					PID:      88,
					shutdown: func(context.Context) error {
						graphStopped = true
						return nil
					},
				}, nil
			}
			localHostApplyGraphBootstrap = func(context.Context, RuntimeConfig, *ManagedGraph) error {
				return tc.graphBootstrapErr
			}

			err := RunOwnedHostWithLayout(context.Background(), io.Discard, eshulocal.Layout{
				WorkspaceID:     "workspace-id",
				WorkspaceRoot:   root,
				OwnerRecordPath: filepath.Join(root, "owner.json"),
				PostgresDir:     filepath.Join(root, "postgres"),
				CacheDir:        filepath.Join(root, "cache"),
				LogsDir:         filepath.Join(root, "logs"),
				GraphDir:        filepath.Join(root, "graph"),
			}, ModeWatch)

			wantErr := tc.bootstrapErr
			if wantErr == nil {
				wantErr = tc.graphBootstrapErr
			}
			if !errors.Is(err, wantErr) {
				t.Fatalf("RunOwnedHostWithLayout() error = %v, want %v", err, wantErr)
			}

			marker, readErr := os.ReadFile(markerPath)
			if readErr != nil {
				t.Fatalf("ReadFile(%q) error = %v, want managedPostgres.Close() to stop Postgres on failure", markerPath, readErr)
			}
			if got := string(marker); got != "-D "+dataDir+" stop -m fast\n" {
				t.Fatalf("pg_ctl stop args = %q, want %q", got, "-D "+dataDir+" stop -m fast\n")
			}
			if tc.wantGraphShutdown && !graphStopped {
				t.Fatal("managed graph shutdown was not called on graph bootstrap failure")
			}
		})
	}
}
