// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

func TestWriteHandshake(t *testing.T) {
	t.Run("emits compact local-host/v1 JSON line", func(t *testing.T) {
		var out bytes.Buffer
		if err := WriteHandshake(ProtocolV1, &out); err != nil {
			t.Fatalf("WriteHandshake() error = %v, want nil", err)
		}
		want := `{"protocol":"local-host/v1","version":1,"commands":["handshake","session","bootstrap-index"]}` + "\n"
		if out.String() != want {
			t.Fatalf("WriteHandshake() stdout = %q, want %q", out.String(), want)
		}
	})

	t.Run("rejects unknown and empty protocols without writing", func(t *testing.T) {
		for _, bad := range []string{"", "   ", "local-host/v2", "v1"} {
			var out bytes.Buffer
			if err := WriteHandshake(bad, &out); err == nil {
				t.Errorf("WriteHandshake(%q) error = nil, want protocol error", bad)
			}
			if out.Len() != 0 {
				t.Errorf("WriteHandshake(%q) wrote %q on error, want empty", bad, out.String())
			}
		}
	})

	t.Run("rejects nil writer", func(t *testing.T) {
		if err := WriteHandshake(ProtocolV1, nil); err == nil {
			t.Fatal("WriteHandshake(nil writer) error = nil, want error")
		}
	})
}

func TestBuildSessionOwnerEnv(t *testing.T) {
	layout := eshulocal.Layout{LogsDir: "/tmp/eshu-logs"}

	t.Run("defaults ESHU_GRAPH_BACKEND to neo4j when unset", func(t *testing.T) {
		env := buildSessionOwnerEnv([]string{"PATH=/usr/bin"}, layout, querycontract.ProfileLocalAuthoritative)
		if got := lastEnvValue(env, "ESHU_QUERY_PROFILE"); got != "local_authoritative" {
			t.Fatalf("ESHU_QUERY_PROFILE = %q, want local_authoritative", got)
		}
		if got := lastEnvValue(env, "ESHU_GRAPH_BACKEND"); got != "neo4j" {
			t.Fatalf("ESHU_GRAPH_BACKEND = %q, want neo4j", got)
		}
		if got := lastEnvValue(env, ProgressModeEnv); got != ProgressModeQuiet {
			t.Fatalf("%s = %q, want %q", ProgressModeEnv, got, ProgressModeQuiet)
		}
		if got := lastEnvValue(env, LogModeEnv); got != LogModeFile {
			t.Fatalf("%s = %q, want %q", LogModeEnv, got, LogModeFile)
		}
		if got := lastEnvValue(env, LogDirEnv); got != layout.LogsDir {
			t.Fatalf("%s = %q, want %q", LogDirEnv, got, layout.LogsDir)
		}
	})

	t.Run("preserves explicit ESHU_GRAPH_BACKEND when already set", func(t *testing.T) {
		env := buildSessionOwnerEnv([]string{"ESHU_GRAPH_BACKEND=nornicdb"}, layout, querycontract.ProfileLocalAuthoritative)
		if got := lastEnvValue(env, "ESHU_GRAPH_BACKEND"); got != "nornicdb" {
			t.Fatalf("ESHU_GRAPH_BACKEND = %q, want nornicdb", got)
		}
	})

	t.Run("treats empty trailing ESHU_GRAPH_BACKEND as unset", func(t *testing.T) {
		env := buildSessionOwnerEnv([]string{"ESHU_GRAPH_BACKEND=nornicdb", "ESHU_GRAPH_BACKEND=   "}, layout, querycontract.ProfileLocalAuthoritative)
		if got := lastEnvValue(env, "ESHU_GRAPH_BACKEND"); got != "neo4j" {
			t.Fatalf("ESHU_GRAPH_BACKEND = %q, want neo4j", got)
		}
	})
}

func stubProtocolSeams(t *testing.T) {
	t.Helper()
	origBuildLayout := BuildLayout
	origReadOwnerRecord := ReadOwnerRecord
	origProcessAlive := ProcessAlive
	origSocketHealthy := SocketHealthy
	origGraphHealthy := GraphHealthy
	origStartChild := StartChildProcess
	origSessionStartOwner := sessionStartOwner
	origSessionStopChild := sessionStopChild
	origSessionReservePort := sessionReservePort
	origSessionWaitHTTP := sessionWaitHTTP
	origSessionStartupTimeout := sessionStartupTimeout
	origSessionPollInterval := sessionPollInterval
	origBootstrapLookPath := bootstrapIndexLookPath
	origBootstrapRun := bootstrapIndexRun
	t.Cleanup(func() {
		BuildLayout = origBuildLayout
		ReadOwnerRecord = origReadOwnerRecord
		ProcessAlive = origProcessAlive
		SocketHealthy = origSocketHealthy
		GraphHealthy = origGraphHealthy
		StartChildProcess = origStartChild
		sessionStartOwner = origSessionStartOwner
		sessionStopChild = origSessionStopChild
		sessionReservePort = origSessionReservePort
		sessionWaitHTTP = origSessionWaitHTTP
		sessionStartupTimeout = origSessionStartupTimeout
		sessionPollInterval = origSessionPollInterval
		bootstrapIndexLookPath = origBootstrapLookPath
		bootstrapIndexRun = origBootstrapRun
	})
}

func TestRunSessionAttachesExistingOwnerRedactsStdoutAndTearsDownOnStdinEOF(t *testing.T) {
	stubProtocolSeams(t)
	t.Setenv("ESHU_API_KEY", "super-secret-api-token")
	t.Setenv("ESHU_POSTGRES_DSN", "postgres://eshu:super-secret-db-pass@127.0.0.1:15439/postgres")
	t.Setenv("NEO4J_PASSWORD", "super-secret-neo4j-pass")
	t.Setenv(LogModeEnv, LogModeTerminal)

	logsDir := t.TempDir()
	layout := eshulocal.Layout{
		WorkspaceRoot:   "/workspace/demo",
		WorkspaceID:     "ws-1234567890",
		OwnerRecordPath: "/workspace/owner.json",
		LogsDir:         logsDir,
	}
	record := eshulocal.OwnerRecord{
		PID:                4242,
		WorkspaceID:        layout.WorkspaceID,
		PostgresPort:       15439,
		PostgresSocketPath: "/tmp/.s.PGSQL.15439",
		Profile:            string(querycontract.ProfileLocalAuthoritative),
		GraphBackend:       string(querycontract.GraphBackendNeo4j),
		GraphUsername:      "admin",
		GraphPassword:      "super-secret-graph-pass",
	}

	BuildLayout = func(root string) (eshulocal.Layout, error) {
		if root != "/workspace/demo" {
			t.Fatalf("BuildLayout(%q), want /workspace/demo", root)
		}
		return layout, nil
	}
	ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) { return record, nil }
	ProcessAlive = func(pid int) bool { return pid == 4242 }
	SocketHealthy = func(string) bool { return true }
	GraphHealthy = func(eshulocal.OwnerRecord) bool { return true }
	sessionStartOwner = func(context.Context, eshulocal.Layout, querycontract.QueryProfile, io.Writer) (*exec.Cmd, error) {
		t.Fatal("sessionStartOwner called when a healthy owner already existed")
		return nil, nil
	}
	sessionReservePort = func() (int, error) { return 19401, nil }

	apiCmd := &exec.Cmd{Path: "eshu-api"}
	var startedAPI childStart
	StartChildProcess = func(name string, args []string, env []string) (*exec.Cmd, error) {
		startedAPI = childStart{name: name, args: append([]string(nil), args...), env: append([]string(nil), env...)}
		return apiCmd, nil
	}
	var waitedURL string
	sessionWaitHTTP = func(_ context.Context, url string, _ time.Duration) error {
		waitedURL = url
		return nil
	}

	var stopped []*exec.Cmd
	sessionStopChild = func(cmd *exec.Cmd, _ time.Duration) error {
		stopped = append(stopped, cmd)
		return nil
	}

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	var stderr bytes.Buffer

	done := make(chan error, 1)
	go func() {
		done <- RunSession(context.Background(), SessionOptions{
			Protocol:      ProtocolV1,
			WorkspaceRoot: "/workspace/demo",
			Stdin:         stdinR,
			Stdout:        stdoutW,
			Stderr:        &stderr,
		})
	}()

	// Read the single discovery line while stdin is still open, proving the
	// record is flushed before RunSession blocks.
	lineBuf := make([]byte, 4096)
	n, err := stdoutR.Read(lineBuf)
	if err != nil {
		t.Fatalf("Read(stdout) error = %v", err)
	}
	rawLine := string(lineBuf[:n])

	// Ensure RunSession is still blocking until stdin closes.
	select {
	case err := <-done:
		t.Fatalf("RunSession returned early before stdin EOF: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	// Simulate parent eshu-cli exit closing stdin.
	if err := stdinW.Close(); err != nil {
		t.Fatalf("stdinW.Close() error = %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunSession() error = %v, want nil on stdin EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunSession did not shut down after stdin EOF")
	}
	_ = stdoutW.Close()
	_ = stdoutR.Close()

	// Verify single-line compact JSON with exact 8 redacted keys.
	if !strings.HasSuffix(rawLine, "\n") || strings.Count(rawLine, "\n") != 1 {
		t.Fatalf("stdout = %q, want exactly one newline-terminated line", rawLine)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(rawLine), &fields); err != nil {
		t.Fatalf("json.Unmarshal(stdout) error = %v: %q", err, rawLine)
	}
	wantKeys := []string{"api_url", "attached", "graph_backend", "profile", "protocol", "version", "workspace_id", "workspace_root"}
	gotKeys := make([]string, 0, len(fields))
	for k := range fields {
		gotKeys = append(gotKeys, k)
	}
	slices.Sort(gotKeys)
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("stdout JSON keys = %v, want exact %v", gotKeys, wantKeys)
	}

	var discovery SessionDiscoveryRecord
	if err := json.Unmarshal([]byte(rawLine), &discovery); err != nil {
		t.Fatalf("json.Unmarshal(discovery) error = %v", err)
	}
	if discovery.Protocol != ProtocolV1 || discovery.Version != 1 ||
		discovery.WorkspaceRoot != layout.WorkspaceRoot || discovery.WorkspaceID != layout.WorkspaceID ||
		discovery.APIURL != "http://127.0.0.1:19401" || !discovery.Attached ||
		discovery.Profile != "local_authoritative" || discovery.GraphBackend != "neo4j" {
		t.Fatalf("discovery = %+v, unexpected field values", discovery)
	}

	// Redaction check: zero credentials, DSNs, passwords, or tokens in stdout.
	lowerOut := strings.ToLower(rawLine)
	for _, forbidden := range []string{
		"postgres://", "password", "dsn", "token", "secret",
		"change-me", "api_key", "neo4j_password", "15439", "admin",
	} {
		if strings.Contains(lowerOut, forbidden) {
			t.Fatalf("stdout leaked forbidden credential substring %q: %q", forbidden, rawLine)
		}
	}

	// Internal ChildEnv check: eshu-api received the owner DSN and forced file logs.
	if startedAPI.name != "eshu-api" {
		t.Fatalf("started child = %q, want eshu-api", startedAPI.name)
	}
	assertArgEquals(t, startedAPI.args, "-addr", "127.0.0.1:19401")
	if got := lastEnvValue(startedAPI.env, "ESHU_POSTGRES_DSN"); !strings.Contains(got, "port=15439") {
		t.Fatalf("eshu-api ESHU_POSTGRES_DSN = %q, want port=15439", got)
	}
	if got := lastEnvValue(startedAPI.env, "ESHU_GRAPH_BACKEND"); got != "neo4j" {
		t.Fatalf("eshu-api ESHU_GRAPH_BACKEND = %q, want neo4j", got)
	}
	if got := lastEnvValue(startedAPI.env, LogModeEnv); got != LogModeFile {
		t.Fatalf("eshu-api %s = %q, want %q so logs never touch stdout", LogModeEnv, got, LogModeFile)
	}
	if waitedURL != "http://127.0.0.1:19401/health" {
		t.Fatalf("waited URL = %q, want http://127.0.0.1:19401/health", waitedURL)
	}

	// Ownership check: ONLY apiCmd was stopped; pre-existing owner was untouched.
	if len(stopped) != 1 || stopped[0] != apiCmd {
		t.Fatalf("stopped commands = %v, want only [apiCmd]", stopped)
	}
}

func TestRunSessionStartsOwnerWhenAbsentAndStopsBothOnCancel(t *testing.T) {
	stubProtocolSeams(t)
	sessionPollInterval = 5 * time.Millisecond

	layout := eshulocal.Layout{
		WorkspaceRoot:   "/workspace/fresh",
		WorkspaceID:     "ws-fresh",
		OwnerRecordPath: "/workspace/fresh/owner.json",
		LogsDir:         t.TempDir(),
	}
	BuildLayout = func(string) (eshulocal.Layout, error) { return layout, nil }

	var polls atomic.Int32
	var ownerStarted atomic.Bool
	ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) {
		if !ownerStarted.Load() || polls.Add(1) < 2 {
			return eshulocal.OwnerRecord{}, os.ErrNotExist
		}
		return eshulocal.OwnerRecord{
			PID:                7777,
			WorkspaceID:        layout.WorkspaceID,
			PostgresPort:       15440,
			PostgresSocketPath: "/tmp/.s.PGSQL.15440",
			Profile:            string(querycontract.ProfileLocalAuthoritative),
			GraphBackend:       string(querycontract.GraphBackendNeo4j),
		}, nil
	}
	ProcessAlive = func(pid int) bool { return pid == 7777 }
	SocketHealthy = func(string) bool { return true }
	GraphHealthy = func(eshulocal.OwnerRecord) bool { return true }

	ownerCmd := &exec.Cmd{Path: "eshu-owner"}
	var gotStartProfile querycontract.QueryProfile
	sessionStartOwner = func(_ context.Context, _ eshulocal.Layout, profile querycontract.QueryProfile, _ io.Writer) (*exec.Cmd, error) {
		gotStartProfile = profile
		ownerStarted.Store(true)
		return ownerCmd, nil
	}
	sessionReservePort = func() (int, error) { return 19402, nil }
	apiCmd := &exec.Cmd{Path: "eshu-api"}
	StartChildProcess = func(name string, args []string, env []string) (*exec.Cmd, error) {
		return apiCmd, nil
	}
	sessionWaitHTTP = func(context.Context, string, time.Duration) error { return nil }

	var mu sync.Mutex
	var stopped []*exec.Cmd
	sessionStopChild = func(cmd *exec.Cmd, _ time.Duration) error {
		mu.Lock()
		stopped = append(stopped, cmd)
		mu.Unlock()
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	stdinR, stdinW := io.Pipe()
	t.Cleanup(func() {
		_ = stdinW.Close()
		_ = stdinR.Close()
	})
	stdoutR, stdoutW := io.Pipe()
	var stderr bytes.Buffer

	done := make(chan error, 1)
	go func() {
		done <- RunSession(ctx, SessionOptions{
			Protocol:      ProtocolV1,
			Profile:       string(querycontract.ProfileLocalAuthoritative),
			WorkspaceRoot: "/workspace/fresh",
			Stdin:         stdinR,
			Stdout:        stdoutW,
			Stderr:        &stderr,
		})
	}()

	lineBuf := make([]byte, 4096)
	n, err := stdoutR.Read(lineBuf)
	if err != nil {
		t.Fatalf("Read(stdout) error = %v", err)
	}
	var discovery SessionDiscoveryRecord
	if err := json.Unmarshal(lineBuf[:n], &discovery); err != nil {
		t.Fatalf("json.Unmarshal(stdout) error = %v", err)
	}
	if discovery.Attached {
		t.Fatal("discovery.Attached = true, want false for a session-started owner")
	}
	if discovery.APIURL != "http://127.0.0.1:19402" {
		t.Fatalf("discovery.APIURL = %q, want http://127.0.0.1:19402", discovery.APIURL)
	}
	if gotStartProfile != querycontract.ProfileLocalAuthoritative {
		t.Fatalf("started owner profile = %q, want local_authoritative", gotStartProfile)
	}
	if !strings.Contains(stderr.String(), "Starting local Eshu service") {
		t.Fatalf("stderr = %q, want startup progress line on stderr (not stdout)", stderr.String())
	}

	// Cancel context (SIGINT/SIGTERM) while stdin stays open.
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunSession() error = %v, want nil on context cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunSession did not shut down after context cancellation")
	}
	_ = stdoutW.Close()
	_ = stdoutR.Close()

	// Both apiCmd and ownerCmd must be stopped in order.
	mu.Lock()
	defer mu.Unlock()
	if len(stopped) != 2 || stopped[0] != apiCmd || stopped[1] != ownerCmd {
		t.Fatalf("stopped commands = %v, want [apiCmd ownerCmd]", stopped)
	}
}

func TestRunSessionStopsStartedOwnerOnValidationAndStartupFailures(t *testing.T) {
	tests := []struct {
		name           string
		record         eshulocal.OwnerRecord
		waitOwnerNever bool
		waitHTTPErr    error
		wantErrSubstr  string
		wantAPIStopped bool
	}{
		{
			name: "started owner uses nornicdb instead of neo4j",
			record: eshulocal.OwnerRecord{
				PID:                9001,
				WorkspaceID:        "ws-1",
				PostgresPort:       15441,
				PostgresSocketPath: "/tmp/.s.PGSQL.15441",
				Profile:            string(querycontract.ProfileLocalAuthoritative),
				GraphBackend:       string(querycontract.GraphBackendNornicDB),
			},
			wantErrSubstr: "neo4j",
		},
		{
			name: "started owner profile mismatches requested profile",
			record: eshulocal.OwnerRecord{
				PID:                9001,
				WorkspaceID:        "ws-1",
				PostgresPort:       15441,
				PostgresSocketPath: "/tmp/.s.PGSQL.15441",
				Profile:            string(querycontract.ProfileLocalLightweight),
			},
			wantErrSubstr: "requires profile",
		},
		{
			name:           "owner readiness wait times out",
			waitOwnerNever: true,
			wantErrSubstr:  "timed out",
		},
		{
			name: "eshu-api health check fails",
			record: eshulocal.OwnerRecord{
				PID:                9001,
				WorkspaceID:        "ws-1",
				PostgresPort:       15441,
				PostgresSocketPath: "/tmp/.s.PGSQL.15441",
				Profile:            string(querycontract.ProfileLocalAuthoritative),
				GraphBackend:       string(querycontract.GraphBackendNeo4j),
			},
			waitHTTPErr:    errors.New("health check boom"),
			wantErrSubstr:  "health check boom",
			wantAPIStopped: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubProtocolSeams(t)
			sessionPollInterval = 5 * time.Millisecond
			sessionStartupTimeout = 30 * time.Millisecond

			layout := eshulocal.Layout{
				WorkspaceRoot:   "/workspace/one",
				WorkspaceID:     "ws-1",
				OwnerRecordPath: "/workspace/one/owner.json",
				LogsDir:         t.TempDir(),
			}
			BuildLayout = func(string) (eshulocal.Layout, error) { return layout, nil }

			var started atomic.Bool
			ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) {
				if !started.Load() || tc.waitOwnerNever {
					return eshulocal.OwnerRecord{}, os.ErrNotExist
				}
				return tc.record, nil
			}
			ProcessAlive = func(pid int) bool { return pid == 9001 }
			SocketHealthy = func(string) bool { return true }
			GraphHealthy = func(eshulocal.OwnerRecord) bool { return true }

			ownerCmd := &exec.Cmd{Path: "eshu-owner"}
			sessionStartOwner = func(context.Context, eshulocal.Layout, querycontract.QueryProfile, io.Writer) (*exec.Cmd, error) {
				started.Store(true)
				return ownerCmd, nil
			}

			apiCmd := &exec.Cmd{Path: "eshu-api"}
			sessionReservePort = func() (int, error) {
				if !tc.wantAPIStopped {
					t.Fatal("sessionReservePort should not be called after validation failure")
				}
				return 19403, nil
			}
			StartChildProcess = func(string, []string, []string) (*exec.Cmd, error) {
				if !tc.wantAPIStopped {
					t.Fatal("StartChildProcess should not be called after validation failure")
				}
				return apiCmd, nil
			}
			sessionWaitHTTP = func(context.Context, string, time.Duration) error {
				return tc.waitHTTPErr
			}

			var stopped []*exec.Cmd
			sessionStopChild = func(cmd *exec.Cmd, _ time.Duration) error {
				stopped = append(stopped, cmd)
				return nil
			}

			var stdout bytes.Buffer
			err := RunSession(context.Background(), SessionOptions{
				Protocol:      ProtocolV1,
				Profile:       string(querycontract.ProfileLocalAuthoritative),
				WorkspaceRoot: "/workspace/one",
				Stdin:         strings.NewReader(""),
				Stdout:        &stdout,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("RunSession() error = %v, want substring %q", err, tc.wantErrSubstr)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty on failure", stdout.String())
			}
			if tc.wantAPIStopped {
				if len(stopped) != 2 || stopped[0] != apiCmd || stopped[1] != ownerCmd {
					t.Fatalf("stopped = %v, want [apiCmd ownerCmd]", stopped)
				}
			} else {
				if len(stopped) != 1 || stopped[0] != ownerCmd {
					t.Fatalf("stopped = %v, want [ownerCmd]", stopped)
				}
			}
		})
	}
}

func TestRunSessionRejectionsDoNotStopPreExistingOwner(t *testing.T) {
	tests := []struct {
		name          string
		protocol      string
		profile       string
		record        eshulocal.OwnerRecord
		socketHealthy bool
		graphHealthy  bool
		wantErrSubstr string
	}{
		{
			name:          "rejects unknown protocol",
			protocol:      "local-host/v9",
			profile:       "local_authoritative",
			wantErrSubstr: "unsupported local-host protocol",
		},
		{
			name:          "rejects non-local profile",
			protocol:      ProtocolV1,
			profile:       "production",
			wantErrSubstr: "supports only",
		},
		{
			name:     "attached nornicdb owner fails closed without stopping it",
			protocol: ProtocolV1,
			profile:  "local_authoritative",
			record: eshulocal.OwnerRecord{
				PID:                5001,
				WorkspaceID:        "ws-1",
				PostgresPort:       15442,
				PostgresSocketPath: "/tmp/.s.PGSQL.15442",
				Profile:            string(querycontract.ProfileLocalAuthoritative),
				GraphBackend:       string(querycontract.GraphBackendNornicDB),
			},
			socketHealthy: true,
			graphHealthy:  true,
			wantErrSubstr: "neo4j",
		},
		{
			name:     "attached lightweight owner mismatches local_authoritative",
			protocol: ProtocolV1,
			profile:  "local_authoritative",
			record: eshulocal.OwnerRecord{
				PID:                5001,
				WorkspaceID:        "ws-1",
				PostgresPort:       15442,
				PostgresSocketPath: "/tmp/.s.PGSQL.15442",
				Profile:            string(querycontract.ProfileLocalLightweight),
			},
			socketHealthy: true,
			graphHealthy:  true,
			wantErrSubstr: "requires profile",
		},
		{
			name:     "attached owner with unhealthy postgres socket fails closed",
			protocol: ProtocolV1,
			profile:  "local_authoritative",
			record: eshulocal.OwnerRecord{
				PID:                5001,
				WorkspaceID:        "ws-1",
				PostgresPort:       15442,
				PostgresSocketPath: "/tmp/.s.PGSQL.15442",
				Profile:            string(querycontract.ProfileLocalAuthoritative),
				GraphBackend:       string(querycontract.GraphBackendNeo4j),
			},
			socketHealthy: false,
			graphHealthy:  true,
			wantErrSubstr: "unhealthy Postgres socket",
		},
		{
			name:     "attached owner with unhealthy graph fails closed",
			protocol: ProtocolV1,
			profile:  "local_authoritative",
			record: eshulocal.OwnerRecord{
				PID:                5001,
				WorkspaceID:        "ws-1",
				PostgresPort:       15442,
				PostgresSocketPath: "/tmp/.s.PGSQL.15442",
				Profile:            string(querycontract.ProfileLocalAuthoritative),
				GraphBackend:       string(querycontract.GraphBackendNeo4j),
			},
			socketHealthy: true,
			graphHealthy:  false,
			wantErrSubstr: "unhealthy graph backend",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubProtocolSeams(t)
			layout := eshulocal.Layout{
				WorkspaceRoot:   "/workspace/one",
				WorkspaceID:     "ws-1",
				OwnerRecordPath: "/workspace/one/owner.json",
				LogsDir:         t.TempDir(),
			}
			BuildLayout = func(string) (eshulocal.Layout, error) { return layout, nil }
			ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) { return tc.record, nil }
			ProcessAlive = func(pid int) bool { return pid == tc.record.PID && pid > 0 }
			SocketHealthy = func(string) bool { return tc.socketHealthy }
			GraphHealthy = func(eshulocal.OwnerRecord) bool { return tc.graphHealthy }
			sessionStartOwner = func(context.Context, eshulocal.Layout, querycontract.QueryProfile, io.Writer) (*exec.Cmd, error) {
				t.Fatal("sessionStartOwner should not be called")
				return nil, nil
			}
			sessionStopChild = func(*exec.Cmd, time.Duration) error {
				t.Fatal("sessionStopChild should never stop a pre-existing owner")
				return nil
			}

			var stdout bytes.Buffer
			err := RunSession(context.Background(), SessionOptions{
				Protocol:      tc.protocol,
				Profile:       tc.profile,
				WorkspaceRoot: "/workspace/one",
				Stdin:         strings.NewReader(""),
				Stdout:        &stdout,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("RunSession() error = %v, want substring %q", err, tc.wantErrSubstr)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty on failure", stdout.String())
			}
		})
	}
}

func TestWaitSessionHTTPReadyAndReservePort(t *testing.T) {
	t.Run("reserveSessionLoopbackPort returns usable port", func(t *testing.T) {
		port, err := reserveSessionLoopbackPort()
		if err != nil {
			t.Fatalf("reserveSessionLoopbackPort() error = %v", err)
		}
		if port <= 0 {
			t.Fatalf("port = %d, want > 0", port)
		}
	})

	t.Run("waitSessionHTTPReady retries until 200", func(t *testing.T) {
		origInterval := sessionPollInterval
		sessionPollInterval = 5 * time.Millisecond
		t.Cleanup(func() { sessionPollInterval = origInterval })

		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		if err := waitSessionHTTPReady(context.Background(), srv.URL+"/health", time.Second); err != nil {
			t.Fatalf("waitSessionHTTPReady() error = %v, want nil", err)
		}
		if attempts.Load() != 3 {
			t.Fatalf("attempts = %d, want 3", attempts.Load())
		}
	})

	t.Run("waitSessionHTTPReady times out on persistent non-200", func(t *testing.T) {
		origInterval := sessionPollInterval
		sessionPollInterval = 5 * time.Millisecond
		t.Cleanup(func() { sessionPollInterval = origInterval })

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		err := waitSessionHTTPReady(context.Background(), srv.URL+"/health", 35*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("waitSessionHTTPReady() error = %v, want timeout", err)
		}
	})
}

func TestRunBootstrapIndexHandsOffChildEnvAndForwardsArgs(t *testing.T) {
	stubProtocolSeams(t)

	layout := eshulocal.Layout{
		WorkspaceRoot:   "/workspace/app",
		WorkspaceID:     "ws-app",
		OwnerRecordPath: "/workspace/app/owner.json",
		LogsDir:         t.TempDir(),
	}
	record := eshulocal.OwnerRecord{
		PID:                8181,
		WorkspaceID:        layout.WorkspaceID,
		PostgresPort:       15443,
		PostgresSocketPath: "/tmp/.s.PGSQL.15443",
		Profile:            string(querycontract.ProfileLocalAuthoritative),
		GraphBackend:       string(querycontract.GraphBackendNornicDB),
		GraphAddress:       "127.0.0.1",
		GraphBoltPort:      17687,
		GraphHTTPPort:      17474,
		GraphUsername:      "admin",
		GraphPassword:      "internal-only-secret",
	}

	BuildLayout = func(string) (eshulocal.Layout, error) { return layout, nil }
	ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) { return record, nil }
	ProcessAlive = func(pid int) bool { return pid == 8181 }
	SocketHealthy = func(string) bool { return true }
	GraphHealthy = func(eshulocal.OwnerRecord) bool { return true }
	bootstrapIndexLookPath = func(name string) (string, error) {
		if name != "eshu-bootstrap-index" {
			t.Fatalf("LookPath(%q), want eshu-bootstrap-index", name)
		}
		return "/usr/local/bin/eshu-bootstrap-index", nil
	}

	var gotBinary string
	var gotArgs []string
	var gotEnv []string
	bootstrapIndexRun = func(_ context.Context, binary string, args []string, env []string, _ io.Reader, stdout, stderr io.Writer) error {
		gotBinary = binary
		gotArgs = append([]string(nil), args...)
		gotEnv = append([]string(nil), env...)
		_, _ = io.WriteString(stdout, "bootstrap-stdout\n")
		_, _ = io.WriteString(stderr, "bootstrap-stderr\n")
		return nil
	}

	var stdout, stderr bytes.Buffer
	err := RunBootstrapIndex(context.Background(), BootstrapIndexOptions{
		Protocol:      ProtocolV1,
		WorkspaceRoot: "/workspace/app",
		BootstrapArgs: []string{"--path", "/workspace/app/repo", "--force"},
		Stdout:        &stdout,
		Stderr:        &stderr,
	})
	if err != nil {
		t.Fatalf("RunBootstrapIndex() error = %v, want nil", err)
	}
	if gotBinary != "/usr/local/bin/eshu-bootstrap-index" {
		t.Fatalf("binary = %q, want /usr/local/bin/eshu-bootstrap-index", gotBinary)
	}
	if want := []string{"--path", "/workspace/app/repo", "--force"}; !slices.Equal(gotArgs, want) {
		t.Fatalf("args = %v, want %v", gotArgs, want)
	}
	for _, key := range []string{"ESHU_POSTGRES_DSN", "ESHU_FACT_STORE_DSN", "ESHU_CONTENT_STORE_DSN"} {
		if got := lastEnvValue(gotEnv, key); !strings.Contains(got, "port=15443") {
			t.Fatalf("%s = %q, want owner port 15443", key, got)
		}
	}
	if got := lastEnvValue(gotEnv, "ESHU_NEO4J_PASSWORD"); got != "internal-only-secret" {
		t.Fatalf("ESHU_NEO4J_PASSWORD = %q, want internal-only-secret", got)
	}
	if got := lastEnvValue(gotEnv, "ESHU_NEO4J_URI"); got != "bolt://127.0.0.1:17687" {
		t.Fatalf("ESHU_NEO4J_URI = %q, want bolt://127.0.0.1:17687", got)
	}
	if stdout.String() != "bootstrap-stdout\n" || stderr.String() != "bootstrap-stderr\n" {
		t.Fatalf("streams = (%q, %q), want direct forwarding", stdout.String(), stderr.String())
	}
}

func TestRunBootstrapIndexStreamsAndPropagatesExitCode(t *testing.T) {
	stubProtocolSeams(t)

	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "eshu-bootstrap-index")
	script := "#!/bin/sh\nprintf 'args=%s dsn=%s\\n' \"$*\" \"$ESHU_POSTGRES_DSN\"\nprintf 'warn-line\\n' >&2\nexit 7\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatalf("WriteFile(fakeBin) error = %v", err)
	}

	layout := eshulocal.Layout{
		WorkspaceRoot:   "/workspace/real",
		WorkspaceID:     "ws-real",
		OwnerRecordPath: "/workspace/real/owner.json",
		LogsDir:         t.TempDir(),
	}
	record := eshulocal.OwnerRecord{
		PID:                8282,
		WorkspaceID:        layout.WorkspaceID,
		PostgresPort:       15444,
		PostgresSocketPath: "/tmp/.s.PGSQL.15444",
		Profile:            string(querycontract.ProfileLocalAuthoritative),
		GraphBackend:       string(querycontract.GraphBackendNeo4j),
	}
	BuildLayout = func(string) (eshulocal.Layout, error) { return layout, nil }
	ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) { return record, nil }
	ProcessAlive = func(pid int) bool { return pid == 8282 }
	SocketHealthy = func(string) bool { return true }
	GraphHealthy = func(eshulocal.OwnerRecord) bool { return true }
	bootstrapIndexLookPath = func(string) (string, error) { return fakeBin, nil }

	var stdout, stderr bytes.Buffer
	err := RunBootstrapIndex(context.Background(), BootstrapIndexOptions{
		Protocol:      ProtocolV1,
		WorkspaceRoot: "/workspace/real",
		BootstrapArgs: []string{"--path", "/repo", "--force"},
		Stdout:        &stdout,
		Stderr:        &stderr,
	})
	if err == nil {
		t.Fatal("RunBootstrapIndex() error = nil, want exit code 7")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("RunBootstrapIndex() error = %T (%v), want wrapped *exec.ExitError", err, err)
	}
	if exitErr.ExitCode() != 7 {
		t.Fatalf("ExitCode() = %d, want 7", exitErr.ExitCode())
	}
	if !strings.Contains(stdout.String(), "args=--path /repo --force") || !strings.Contains(stdout.String(), "port=15444") {
		t.Fatalf("stdout = %q, want forwarded args and owner DSN", stdout.String())
	}
	if stderr.String() != "warn-line\n" {
		t.Fatalf("stderr = %q, want warn-line\\n", stderr.String())
	}
}

func TestRunBootstrapIndexFailsClosed(t *testing.T) {
	tests := []struct {
		name          string
		protocol      string
		readErr       error
		record        eshulocal.OwnerRecord
		alive         bool
		socketHealthy bool
		graphHealthy  bool
		lookPathErr   error
		wantErrSubstr string
	}{
		{
			name:          "bad protocol",
			protocol:      "local-host/v0",
			wantErrSubstr: "unsupported local-host protocol",
		},
		{
			name:          "missing owner record",
			protocol:      ProtocolV1,
			readErr:       os.ErrNotExist,
			wantErrSubstr: "no running healthy local Eshu service owner",
		},
		{
			name:     "dead owner pid",
			protocol: ProtocolV1,
			record: eshulocal.OwnerRecord{
				PID:                9999,
				WorkspaceID:        "ws-fc",
				PostgresPort:       15445,
				PostgresSocketPath: "/tmp/.s.PGSQL.15445",
			},
			alive:         false,
			wantErrSubstr: "no running healthy local Eshu service owner",
		},
		{
			name:     "unhealthy postgres socket",
			protocol: ProtocolV1,
			record: eshulocal.OwnerRecord{
				PID:                9999,
				WorkspaceID:        "ws-fc",
				PostgresPort:       15445,
				PostgresSocketPath: "/tmp/.s.PGSQL.15445",
			},
			alive:         true,
			socketHealthy: false,
			wantErrSubstr: "unhealthy Postgres socket",
		},
		{
			name:     "unhealthy graph backend",
			protocol: ProtocolV1,
			record: eshulocal.OwnerRecord{
				PID:                9999,
				WorkspaceID:        "ws-fc",
				PostgresPort:       15445,
				PostgresSocketPath: "/tmp/.s.PGSQL.15445",
				Profile:            string(querycontract.ProfileLocalAuthoritative),
				GraphBackend:       string(querycontract.GraphBackendNeo4j),
			},
			alive:         true,
			socketHealthy: true,
			graphHealthy:  false,
			wantErrSubstr: "unhealthy graph backend",
		},
		{
			name:     "missing eshu-bootstrap-index binary",
			protocol: ProtocolV1,
			record: eshulocal.OwnerRecord{
				PID:                9999,
				WorkspaceID:        "ws-fc",
				PostgresPort:       15445,
				PostgresSocketPath: "/tmp/.s.PGSQL.15445",
				Profile:            string(querycontract.ProfileLocalAuthoritative),
				GraphBackend:       string(querycontract.GraphBackendNeo4j),
			},
			alive:         true,
			socketHealthy: true,
			graphHealthy:  true,
			lookPathErr:   exec.ErrNotFound,
			wantErrSubstr: "eshu-bootstrap-index binary not found in PATH",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubProtocolSeams(t)
			layout := eshulocal.Layout{
				WorkspaceRoot:   "/workspace/fc",
				WorkspaceID:     "ws-fc",
				OwnerRecordPath: "/workspace/fc/owner.json",
				LogsDir:         t.TempDir(),
			}
			BuildLayout = func(string) (eshulocal.Layout, error) { return layout, nil }
			ReadOwnerRecord = func(string) (eshulocal.OwnerRecord, error) { return tc.record, tc.readErr }
			ProcessAlive = func(int) bool { return tc.alive }
			SocketHealthy = func(string) bool { return tc.socketHealthy }
			GraphHealthy = func(eshulocal.OwnerRecord) bool { return tc.graphHealthy }
			bootstrapIndexLookPath = func(string) (string, error) {
				if tc.lookPathErr != nil {
					return "", tc.lookPathErr
				}
				return "/usr/bin/eshu-bootstrap-index", nil
			}
			bootstrapIndexRun = func(context.Context, string, []string, []string, io.Reader, io.Writer, io.Writer) error {
				t.Fatal("bootstrapIndexRun should not be called on fail-closed preflight")
				return nil
			}

			err := RunBootstrapIndex(context.Background(), BootstrapIndexOptions{
				Protocol:      tc.protocol,
				WorkspaceRoot: "/workspace/fc",
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("RunBootstrapIndex() error = %v, want substring %q", err, tc.wantErrSubstr)
			}
		})
	}
}

func TestRunSessionRejectsLocalLightweightProfile(t *testing.T) {
	stubProtocolSeams(t)
	BuildLayout = func(string) (eshulocal.Layout, error) {
		t.Fatal("BuildLayout must not be called when --profile is unsupported")
		return eshulocal.Layout{}, nil
	}

	var stdout bytes.Buffer
	err := RunSession(context.Background(), SessionOptions{
		Protocol:      ProtocolV1,
		Profile:       string(querycontract.ProfileLocalLightweight),
		WorkspaceRoot: "/workspace/lightweight",
		Stdout:        &stdout,
		Stderr:        io.Discard,
	})
	if err == nil || !strings.Contains(err.Error(), "local_authoritative") {
		t.Fatalf("RunSession(local_lightweight) error = %v, want local_authoritative rejection", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on rejected profile", stdout.String())
	}
}
