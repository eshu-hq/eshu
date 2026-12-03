// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"log/slog"
	"time"

	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// codeGraphDriver is the minimal Bolt driver surface the lazy handle holds:
// connectivity verification and release. Session creation stays in neo4j.go
// (newCodeGraphReader, next to the driver-owning constructor), so this file
// never imports the driver module (depguard query-no-graph-driver).
type codeGraphDriver interface {
	VerifyConnectivity(ctx context.Context) error
	Close(ctx context.Context) error
}

// CodeGraph is the lazy shared Bolt driver handle behind the code mounts:
// one driver per process, opened from the upstream Neo4j env through the
// injected getenv exactly as the core runtime reads it
// (internal/runtime.LoadNeo4jConfig: ESHU_NEO4J_*/NEO4J_*,
// ESHU_GRAPH_BACKEND, upstream defaults). There is no ESHU_API_* fork: a
// satellite shares the same variable names as core-api.
//
// Open validates the env and builds the driver without dialing and without
// verifying: the handle is usable immediately, and Verify reports
// connectivity on demand. This is a deliberate deviation from
// internalruntime.OpenNeo4jDriver, which verifies before returning. A
// failed Open leaves nothing behind (no driver to close); a failed Verify
// leaves a closable handle.
//
// The credential the env names must belong to a dedicated user holding a
// read-only role: every read runs in a read-mode session (defense in
// depth), and Neo4j Community has no roles, so the same credential can
// write there. Satellite provisioning docs live outside this package.
//
// The zero value is not usable: construct with OpenCodeGraph. Methods on a
// nil handle are safe: Reader returns a literal nil interface (so a mounted
// handler answers its staying fail-closed status), Verify reports an
// error, Backend reports the zero backend, MaxConns reports zero, and
// Close reports nil.
type CodeGraph struct {
	driver        codeGraphDriver
	database      string
	backend       GraphBackend
	maxConns      int
	verifyTimeout time.Duration
	logger        *slog.Logger
	instruments   *telemetry.Instruments
}

// OpenCodeGraph opens the lazy shared Bolt driver handle for the code
// mounts from the upstream Neo4j env. It returns an error, and no handle,
// when the env is invalid (missing URI/username/password, an unknown
// ESHU_GRAPH_BACKEND, or a zero pool size), before any dial. The driver is
// constructed with BasicAuth and the shared pool tuning
// (internalruntime.ApplyNeo4jConfig); the database default derives from
// the backend (neo4j for the Neo4j backend, nornic otherwise) unless
// ESHU_NEO4J_DATABASE/NEO4J_DATABASE names one.
func OpenCodeGraph(ctx context.Context, getenv func(string) string, logger *slog.Logger, instruments *telemetry.Instruments) (*CodeGraph, error) {
	_ = ctx
	backend, err := internalruntime.LoadGraphBackend(getenv)
	if err != nil {
		return nil, err
	}
	driver, cfg, err := internalruntime.NewNeo4jDriverLazy(getenv)
	if err != nil {
		return nil, err
	}
	return &CodeGraph{
		driver:        driver,
		database:      cfg.DatabaseName,
		backend:       GraphBackend(backend),
		maxConns:      cfg.MaxConnectionPoolSize,
		verifyTimeout: cfg.VerifyTimeout,
		logger:        logger,
		instruments:   instruments,
	}, nil
}

// Reader returns the read-only graph executor the code mounts serve
// through: newCodeGraphReader over the shared driver and database with
// the handle's logger and instruments, exactly as core-api wires it. A nil
// handle returns a literal nil GraphQuery interface, so a mounted handler
// answers its staying fail-closed status instead of panicking.
func (g *CodeGraph) Reader() GraphQuery {
	if g == nil {
		return nil
	}
	return newCodeGraphReader(
		g.driver,
		g.database,
		WithNeo4jReaderObservability(g.logger, g.instruments),
	)
}

// Verify checks driver connectivity, bounded by the smaller of the
// caller's context and ESHU_NEO4J_VERIFY_TIMEOUT. A failed Verify leaves
// the handle closable: Close still releases the driver.
func (g *CodeGraph) Verify(ctx context.Context) error {
	if g == nil {
		return errors.New("query: code graph handle is nil")
	}
	verifyCtx, cancel := context.WithTimeout(ctx, g.verifyTimeout)
	defer cancel()
	return g.driver.VerifyConnectivity(verifyCtx)
}

// Backend reports the configured graph backend: the runtime backend
// converted explicitly to the query contract backend. The two types are
// distinct (equal strings), so the conversion is pinned, not assumed.
func (g *CodeGraph) Backend() GraphBackend {
	if g == nil {
		return ""
	}
	return g.backend
}

// MaxConns reports the effective ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE
// (upstream default 100). A satellite deployment must set the variable
// explicitly and budget-check MaxConns against its connection ceiling: the
// default sizes one shared driver, not one tenant.
func (g *CodeGraph) MaxConns() int {
	if g == nil {
		return 0
	}
	return g.maxConns
}

// Close releases the driver. It is safe on a nil handle and after a
// failed Verify.
func (g *CodeGraph) Close(ctx context.Context) error {
	if g == nil {
		return nil
	}
	return g.driver.Close(ctx)
}
