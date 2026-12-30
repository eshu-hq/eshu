// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploycontract

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// runtimeDefaultPostgresMaxOpenConns mirrors the per-process pool ceiling in
// go/internal/runtime/data_stores.go (defaultPostgresMaxOpenConns). It lives
// here, instead of importing the unexported runtime identifier, because this
// package pins deploy files with no Go production dependency. Both
// TestRuntimePostgresPoolDefaultsPinned (in internal/runtime) and
// TestDeployContractPostgresPoolMirrorsMatchRuntimeSource (below) fail if
// either side drifts.
const runtimeDefaultPostgresMaxOpenConns = 30

// runtimePostgresDSNEnvKeys mirrors the DSN env keys in
// go/internal/runtime/data_stores.go (postgresDSNEnvKeys): a compose service
// carrying any of them opens a Postgres pool. See
// runtimeDefaultPostgresMaxOpenConns for the update protocol.
var runtimePostgresDSNEnvKeys = []string{
	"ESHU_FACT_STORE_DSN",
	"ESHU_CONTENT_STORE_DSN",
	"ESHU_POSTGRES_DSN",
}

// TestComposePostgresMaxConnectionsCoversPoolBudget enforces the #4456 runtime
// connection-budget invariant: the Postgres server's max_connections must be at
// least as large as the sum of every runtime's per-process pool ceiling, so a
// repo-scale run cannot exhaust connections ("too many clients") merely by
// starting the standard service set.
//
// Peak demand = (number of services that open a Postgres pool) *
// runtimeDefaultPostgresMaxOpenConns, plus one connection per reducer for the
// secret-lines repair's dedicated lock pool. If a new pool-holding service is added, or the
// per-process pool default is raised, without lifting max_connections, this test
// fails — keeping the envelope coherent by construction.
func TestComposePostgresMaxConnectionsCoversPoolBudget(t *testing.T) {
	t.Parallel()

	// These two standalone compose files define their own postgres service. The
	// remote-e2e stack extends the base postgres (inheriting max_connections) but
	// adds many more pool-holding services, so it is checked separately in
	// TestRemoteE2EStackFitsConnectionBudget — inheriting the ceiling is only safe
	// if the ceiling also covers remote-e2e's larger demand.
	for _, fileName := range []string{"docker-compose.yaml", "docker-compose.neo4j.yml"} {
		doc := readComposeDocument(t, fileName)

		poolServices := postgresPoolServiceCount(doc)
		if poolServices == 0 {
			t.Fatalf("%s: found no services with a Postgres pool; the budget check cannot be evaluated", fileName)
		}
		if reducerLockPoolConnections(doc) == 0 {
			t.Fatalf("%s: found no eshu-reducer service; the secret-lines lock pool term of the budget would silently vanish", fileName)
		}
		peakDemand := poolServices*runtimeDefaultPostgresMaxOpenConns + reducerLockPoolConnections(doc)

		maxConns, err := composePostgresMaxConnections(doc)
		if err != nil {
			t.Fatalf("%s: %v", fileName, err)
		}
		// Require headroom above the worst-case pool budget for reserved/admin
		// connections: Postgres superuser_reserved_connections plus operator psql,
		// the admin-status probe, and transient tooling. Without this margin the
		// stack could sit at exactly max_connections and refuse the operator's own
		// diagnostic session at the worst moment.
		if maxConns < peakDemand+reservedAdminConnections {
			t.Fatalf("%s: postgres max_connections=%d is below the worst-case pool budget %d + %d reserved/admin (%d pool-holding services * %d per-process pool); raise ESHU_PG_MAX_CONNECTIONS or lower ESHU_POSTGRES_MAX_OPEN_CONNS",
				fileName, maxConns, peakDemand, reservedAdminConnections, poolServices, runtimeDefaultPostgresMaxOpenConns)
		}
	}
}

// reservedAdminConnections is the headroom the budget must leave above the sum of
// per-process pools for superuser_reserved_connections, an operator psql session,
// the admin-status probe, and transient tooling.
const reservedAdminConnections = 20

// reducerLockPoolConnections is the extra connection each reducer opens while a
// secret-lines rebuild runs (#8833): the Repairer pins its advisory lock on a
// dedicated one-connection pool so the rebuild keeps the shared pool's whole
// capacity. The shared pool still peaks at runtimeDefaultPostgresMaxOpenConns, so a
// reducer's worst case is that plus one.
func reducerLockPoolConnections(doc composeDocument) int {
	n := 0
	for _, service := range doc.Services {
		if strings.Contains(fmt.Sprint(service.Command), "eshu-reducer") {
			n++
		}
	}
	return n
}

// TestRemoteE2EStackFitsConnectionBudget checks the remote-e2e proof stack, which
// `extends` the base postgres (inheriting its max_connections) but composes many
// more pool-holding services via its include files — notably the full collector
// fleet. Inheriting the base ceiling is only safe if that ceiling also covers this
// larger stack; otherwise a remote proof run can exhaust connections while the base
// check stays green.
func TestRemoteE2EStackFitsConnectionBudget(t *testing.T) {
	t.Parallel()

	// The remote-e2e postgres must extend the base service so it inherits the
	// budgeted ceiling rather than defining its own (unbudgeted) one.
	foundation := readComposeDocument(t, "docker-compose.remote-e2e.foundation.yaml")
	pg, ok := foundation.Services["postgres"]
	if !ok || pg.Extends == nil {
		t.Fatal("docker-compose.remote-e2e.foundation.yaml postgres must extend the base postgres so it inherits the connection budget")
	}

	merged := mergeComposeServices(t,
		"docker-compose.remote-e2e.foundation.yaml",
		"docker-compose.remote-e2e.runtime.yaml",
		"docker-compose.remote-e2e.seed.yaml",
	)
	poolServices := postgresPoolServiceCount(merged)
	if poolServices == 0 {
		t.Fatal("remote-e2e merged stack has no Postgres pool services; the budget check cannot be evaluated")
	}
	peakDemand := poolServices*runtimeDefaultPostgresMaxOpenConns + reducerLockPoolConnections(merged)

	// The remote-e2e postgres inherits max_connections from the base compose.
	base := readComposeDocument(t, "docker-compose.yaml")
	maxConns, err := composePostgresMaxConnections(base)
	if err != nil {
		t.Fatalf("base postgres max_connections: %v", err)
	}
	if maxConns < peakDemand+reservedAdminConnections {
		t.Fatalf("remote-e2e stack: inherited max_connections=%d is below its pool budget %d + %d reserved (%d pool-holding services * %d per-process pool); raise ESHU_PG_MAX_CONNECTIONS to cover the remote-e2e collector fleet",
			maxConns, peakDemand, reservedAdminConnections, poolServices, runtimeDefaultPostgresMaxOpenConns)
	}
}

// mergeComposeServices reads several compose files and merges their service maps
// (later files override earlier on name collision), approximating docker compose's
// include/merge for the pool-budget count.
func mergeComposeServices(t *testing.T, fileNames ...string) composeDocument {
	t.Helper()
	merged := composeDocument{Services: map[string]composeService{}}
	for _, fileName := range fileNames {
		doc := readComposeDocument(t, fileName)
		for name, svc := range doc.Services {
			merged.Services[name] = svc
		}
	}
	return merged
}

// postgresPoolServiceCount counts services that open a Postgres connection pool,
// i.e. those carrying any of the runtime's DSN env keys (runtimePostgresDSNEnvKeys:
// ESHU_FACT_STORE_DSN, ESHU_CONTENT_STORE_DSN, ESHU_POSTGRES_DSN — the same set
// LoadPostgresConfig resolves, so a service configured with only a content or
// fact DSN is still counted). Transient (db-migrate) and profile-gated
// (workflow-coordinator) services are included: they can all be live
// simultaneously during a run, so the budget must cover them.
//
// Assumes one pool per service; a service that opened multiple sql.DB pools would
// be undercounted and must be modelled explicitly.
func postgresPoolServiceCount(doc composeDocument) int {
	n := 0
	for _, service := range doc.Services {
		if service.Environment == nil {
			continue
		}
		for _, key := range runtimePostgresDSNEnvKeys {
			if _, ok := service.Environment[key]; ok {
				n++
				break
			}
		}
	}
	return n
}

// composePostgresMaxConnections extracts the default max_connections the postgres
// service is started with, parsing the `-c max_connections=${ESHU_PG_MAX_CONNECTIONS:-N}`
// (or bare `max_connections=N`) token from its command list.
func composePostgresMaxConnections(doc composeDocument) (int, error) {
	pg, ok := doc.Services["postgres"]
	if !ok {
		return 0, fmt.Errorf("no postgres service defined")
	}
	args, ok := pg.Command.([]any)
	if !ok {
		return 0, fmt.Errorf("postgres command is not a list")
	}
	for _, raw := range args {
		token, ok := raw.(string)
		if !ok || !strings.Contains(token, "max_connections=") {
			continue
		}
		value := token[strings.Index(token, "max_connections=")+len("max_connections="):]
		// value is either "N" or "${ESHU_PG_MAX_CONNECTIONS:-N}"
		if idx := strings.Index(value, ":-"); idx >= 0 {
			value = value[idx+2:]
			value = strings.TrimRight(value, "}")
		}
		value = strings.TrimSpace(value)
		n, err := strconv.Atoi(value)
		if err != nil {
			return 0, fmt.Errorf("cannot parse max_connections from %q: %w", token, err)
		}
		return n, nil
	}
	return 0, fmt.Errorf("postgres command does not set max_connections")
}

// requiredPostgresDiagnosticFlags are the server settings every default
// compose stack must start Postgres with so slow statements are never hidden
// again (#7596): pg_stat_statements needs shared_preload_libraries at server
// start and compute_query_id for stable statement ids. pg_stat_statements.track
// stays "top" in the default stacks; the read-api latency gate override raises
// it to "all" on its own. track_io_timing is deliberately NOT a default: it
// adds a clock read to every block read and is an operator opt-in (see
// docs/public/reference/postgres-diagnostics.md).
var requiredPostgresDiagnosticFlags = []string{
	"shared_preload_libraries=pg_stat_statements",
	"compute_query_id=on",
	"pg_stat_statements.max=10000",
	"pg_stat_statements.track=top",
}

// TestComposePostgresPreloadsStatementStats fails when a default compose
// stack's postgres service lacks one of the diagnostic settings. Without the
// preload the extension cannot be created and a slow statement leaves no trace
// (#7596).
func TestComposePostgresPreloadsStatementStats(t *testing.T) {
	t.Parallel()

	for _, fileName := range []string{"docker-compose.yaml", "docker-compose.neo4j.yml"} {
		doc := readComposeDocument(t, fileName)
		pg, ok := doc.Services["postgres"]
		if !ok {
			t.Fatalf("%s: no postgres service defined", fileName)
		}
		args, ok := pg.Command.([]any)
		if !ok {
			t.Fatalf("%s: postgres command is not a list", fileName)
		}
		have := map[string]bool{}
		for _, raw := range args {
			if token, ok := raw.(string); ok {
				have[token] = true
			}
		}
		for _, flag := range requiredPostgresDiagnosticFlags {
			if !have[flag] {
				t.Errorf("%s: postgres command is missing -c %s; without it a slow statement stays invisible (see docs/public/reference/postgres-diagnostics.md)", fileName, flag)
			}
		}
	}
}

// TestDeployContractPostgresPoolMirrorsMatchRuntimeSource closes the two-way
// drift check against go/internal/runtime/data_stores.go without adding a Go
// production import: lowering runtimeDefaultPostgresMaxOpenConns or dropping a
// DSN env key here fails immediately against the parsed runtime source.
func TestDeployContractPostgresPoolMirrorsMatchRuntimeSource(t *testing.T) {
	t.Parallel()

	srcPath := filepath.Join(repositoryRoot(t), "go", "internal", "runtime", "data_stores.go")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, srcPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", srcPath, err)
	}

	var gotMaxConns int
	var foundMaxConns bool
	var gotDSNKeys []string
	var foundDSNKeys bool

	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			valSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range valSpec.Names {
				if i >= len(valSpec.Values) {
					continue
				}
				switch name.Name {
				case "defaultPostgresMaxOpenConns":
					lit, ok := valSpec.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.INT {
						t.Fatalf("defaultPostgresMaxOpenConns in %s is not an integer literal", srcPath)
					}
					v, err := strconv.Atoi(lit.Value)
					if err != nil {
						t.Fatalf("parse defaultPostgresMaxOpenConns %q: %v", lit.Value, err)
					}
					gotMaxConns = v
					foundMaxConns = true
				case "postgresDSNEnvKeys":
					comp, ok := valSpec.Values[i].(*ast.CompositeLit)
					if !ok {
						t.Fatalf("postgresDSNEnvKeys in %s is not a composite literal", srcPath)
					}
					for _, elt := range comp.Elts {
						lit, ok := elt.(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							t.Fatalf("postgresDSNEnvKeys element in %s is not a string literal", srcPath)
						}
						unquoted, err := strconv.Unquote(lit.Value)
						if err != nil {
							t.Fatalf("unquote postgresDSNEnvKeys element %q: %v", lit.Value, err)
						}
						gotDSNKeys = append(gotDSNKeys, unquoted)
					}
					foundDSNKeys = true
				}
			}
		}
	}

	if !foundMaxConns {
		t.Fatalf("defaultPostgresMaxOpenConns not found in %s", srcPath)
	}
	if !foundDSNKeys {
		t.Fatalf("postgresDSNEnvKeys not found in %s", srcPath)
	}
	if runtimeDefaultPostgresMaxOpenConns != gotMaxConns {
		t.Fatalf("runtimeDefaultPostgresMaxOpenConns = %d, want %d from %s",
			runtimeDefaultPostgresMaxOpenConns, gotMaxConns, srcPath)
	}
	if !slices.Equal(runtimePostgresDSNEnvKeys, gotDSNKeys) {
		t.Fatalf("runtimePostgresDSNEnvKeys = %v, want %v from %s",
			runtimePostgresDSNEnvKeys, gotDSNKeys, srcPath)
	}
}
