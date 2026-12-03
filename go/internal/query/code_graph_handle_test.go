// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
)

// mapGetenv builds the injected env the handle reads: no process env, so
// the tests stay hermetic.
func mapGetenv(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// deadPortEnv points at a refused loopback port with valid-shaped creds: a
// lazy open must succeed without dialing it.
func deadPortEnv(extra map[string]string) map[string]string {
	vars := map[string]string{
		"ESHU_NEO4J_URI":      "bolt://127.0.0.1:1",
		"ESHU_NEO4J_USERNAME": "neo4j",
		"ESHU_NEO4J_PASSWORD": "x",
	}
	for k, v := range extra {
		vars[k] = v
	}
	return vars
}

// TestOpenCodeGraphBadEnvFailsWithoutHandle proves a bad env is an Open
// error that leaves nothing behind: no handle, so nothing to close.
func TestOpenCodeGraphBadEnvFailsWithoutHandle(t *testing.T) {
	t.Parallel()
	for name, vars := range map[string]map[string]string{
		"missing uri":      {"ESHU_NEO4J_USERNAME": "neo4j", "ESHU_NEO4J_PASSWORD": "x"},
		"missing username": {"ESHU_NEO4J_URI": "bolt://127.0.0.1:1", "ESHU_NEO4J_PASSWORD": "x"},
		"missing password": {"ESHU_NEO4J_URI": "bolt://127.0.0.1:1", "ESHU_NEO4J_USERNAME": "neo4j"},
		"bad backend":      deadPortEnv(map[string]string{"ESHU_GRAPH_BACKEND": "titan"}),
		"zero pool":        deadPortEnv(map[string]string{"ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE": "0"}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			handle, err := OpenCodeGraph(context.Background(), mapGetenv(vars), slog.Default(), nil)
			if err == nil {
				t.Fatal("OpenCodeGraph(bad env) = nil error; want a config error")
			}
			if handle != nil {
				t.Fatalf("OpenCodeGraph(bad env) = %#v; want no handle", handle)
			}
		})
	}
}

// TestOpenCodeGraphIsLazy proves Open dials nothing and verifies nothing:
// a refused loopback port still opens, because connectivity is Verify's
// job, not Open's.
func TestOpenCodeGraphIsLazy(t *testing.T) {
	t.Parallel()
	handle, err := OpenCodeGraph(context.Background(), mapGetenv(deadPortEnv(nil)), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph(dead port) = %v; want a lazy handle", err)
	}
	t.Cleanup(func() { _ = handle.Close(context.Background()) })
	if handle.Reader() == nil {
		t.Fatal("lazy handle Reader() = nil; want a reader")
	}
}

// TestCodeGraphVerifyHonorsTimeout proves Verify is bounded by the caller
// context: a canceled context against an unroutable host fails promptly
// instead of dialing past the cancellation. The driver wraps the
// cancellation in its own connectivity error, so the test pins promptness
// and failure, not the wrapped sentinel.
func TestCodeGraphVerifyHonorsTimeout(t *testing.T) {
	t.Parallel()
	vars := deadPortEnv(nil)
	vars["ESHU_NEO4J_URI"] = "bolt://192.0.2.1:7687"
	handle, err := OpenCodeGraph(context.Background(), mapGetenv(vars), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err = handle.Verify(ctx)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("Verify(canceled) took %v; want a prompt context error", elapsed)
	}
	if err == nil {
		t.Fatal("Verify(canceled) = nil; want a connectivity error")
	}
}

// TestCodeGraphFailedVerifyHandleClosesClean proves a failed Verify leaves
// a closable handle: the driver still releases.
func TestCodeGraphFailedVerifyHandleClosesClean(t *testing.T) {
	t.Parallel()
	handle, err := OpenCodeGraph(context.Background(), mapGetenv(deadPortEnv(nil)), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph: %v", err)
	}
	if err := handle.Verify(context.Background()); err == nil {
		t.Fatal("Verify(dead port) = nil; want a connectivity error")
	}
	if err := handle.Close(context.Background()); err != nil {
		t.Fatalf("Close after failed Verify = %v; want nil", err)
	}
}

// TestCodeGraphBackendAndMaxConnsReflectEnv proves Backend and MaxConns
// follow the upstream env, including the backend-driven database default.
func TestCodeGraphBackendAndMaxConnsReflectEnv(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		vars     map[string]string
		backend  string
		database string
		maxConns int
	}{
		{"defaults", deadPortEnv(nil), "nornicdb", "nornic", 100},
		{"neo4j backend", deadPortEnv(map[string]string{"ESHU_GRAPH_BACKEND": "neo4j"}), "neo4j", "neo4j", 100},
		{"explicit database", deadPortEnv(map[string]string{"ESHU_NEO4J_DATABASE": "code"}), "nornicdb", "code", 100},
		{"explicit pool", deadPortEnv(map[string]string{"ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE": "7"}), "nornicdb", "nornic", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handle, err := OpenCodeGraph(context.Background(), mapGetenv(tc.vars), slog.Default(), nil)
			if err != nil {
				t.Fatalf("OpenCodeGraph: %v", err)
			}
			t.Cleanup(func() { _ = handle.Close(context.Background()) })
			if got := string(handle.Backend()); got != tc.backend {
				t.Errorf("Backend() = %q; want %q", got, tc.backend)
			}
			if handle.database != tc.database {
				t.Errorf("database = %q; want %q", handle.database, tc.database)
			}
			if got := handle.MaxConns(); got != tc.maxConns {
				t.Errorf("MaxConns() = %d; want %d", got, tc.maxConns)
			}
		})
	}
}

// TestCodeGraphBackendConversionIsExplicit pins that the handle backend is
// the query contract backend converted explicitly from the runtime
// backend: equal strings, distinct types.
func TestCodeGraphBackendConversionIsExplicit(t *testing.T) {
	t.Parallel()
	runtimeBackend, err := internalruntime.LoadGraphBackend(mapGetenv(deadPortEnv(map[string]string{"ESHU_GRAPH_BACKEND": "neo4j"})))
	if err != nil {
		t.Fatalf("LoadGraphBackend: %v", err)
	}
	handle, err := OpenCodeGraph(context.Background(), mapGetenv(deadPortEnv(map[string]string{"ESHU_GRAPH_BACKEND": "neo4j"})), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close(context.Background()) })
	// query.GraphBackend is an alias of the contract backend, so := keeps the
	// same contract type without restating it (staticcheck ST1023); the pin
	// below still asserts the value equals the runtime backend and the Neo4j
	// contract constant.
	contract := handle.Backend()
	if string(contract) != string(runtimeBackend) {
		t.Fatalf("Backend() = %q; runtime backend = %q; want equal strings", string(contract), string(runtimeBackend))
	}
	if contract != querycontract.GraphBackendNeo4j {
		t.Fatalf("Backend() = %q; want the neo4j contract backend", string(contract))
	}
}

// TestCodeGraphNilReaderIsLiteralNil proves a nil handle's Reader is a
// literal nil interface, so a mounted handler answers its staying
// fail-closed status instead of panicking on a typed-nil reader.
func TestCodeGraphNilReaderIsLiteralNil(t *testing.T) {
	t.Parallel()
	var handle *CodeGraph
	if reader := handle.Reader(); reader != nil {
		t.Fatalf("nil handle Reader() = %#v; want a literal nil interface", reader)
	}
}

// TestCodeGraphVerifyTimeoutFollowsEnv proves the Verify bound comes from
// ESHU_NEO4J_VERIFY_TIMEOUT, defaulting to the upstream ten seconds.
func TestCodeGraphVerifyTimeoutFollowsEnv(t *testing.T) {
	t.Parallel()
	configured, err := OpenCodeGraph(context.Background(), mapGetenv(deadPortEnv(map[string]string{"ESHU_NEO4J_VERIFY_TIMEOUT": "2s"})), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph: %v", err)
	}
	t.Cleanup(func() { _ = configured.Close(context.Background()) })
	if configured.verifyTimeout != 2*time.Second {
		t.Errorf("verifyTimeout = %v; want 2s", configured.verifyTimeout)
	}
	def, err := OpenCodeGraph(context.Background(), mapGetenv(deadPortEnv(nil)), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph: %v", err)
	}
	t.Cleanup(func() { _ = def.Close(context.Background()) })
	if def.verifyTimeout != 10*time.Second {
		t.Errorf("default verifyTimeout = %v; want the upstream 10s", def.verifyTimeout)
	}
}
