// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Env carries the stateless dependencies required by delta-overlay readers
// without importing the root storage/postgres package.
type Env struct {
	// DB is the Postgres query handle for the overlay read.
	DB db.ExecQueryer
	// Instruments holds optional OpenTelemetry metrics recorded by overlay reads.
	Instruments *telemetry.Instruments
	// Logger holds an optional structured logger for overlay diagnostics.
	Logger *slog.Logger
}

// Target is one scope whose active generation is a delta.
type Target struct {
	// ScopeID is the ingestion scope identifier.
	ScopeID string
	// GenerationID is the scope's active delta generation identifier.
	GenerationID string
	// Commits holds the resolved baseline and union-base commit SHAs.
	Commits deltachain.Commits
	// BaseCandidates lists candidate prior generation IDs to probe for base rows.
	BaseCandidates []string
	// DeltaIncremental reports whether the active delta uses incremental chaining.
	DeltaIncremental bool
}

// Snapshot holds one reader call's delta-overlay state: an Env bound to one
// read-only repeatable-read transaction, and the delta-target lookup read at
// most once and shared by every leg of the call.
type Snapshot struct {
	env         Env
	targets     []Target
	targetsRead bool
}

// WithSnapshot runs read inside one read-only repeatable-read transaction and
// passes a Snapshot whose Env uses the read-only snapshot queryer. Nested
// calls on the snapshot's Env reuse the enclosing snapshot without starting a
// second transaction.
func WithSnapshot(ctx context.Context, env Env, read func(*Snapshot) error) error {
	return pgshared.WithReadOnlyRepeatableRead(ctx, env.DB, func(queryer db.Queryer) error {
		snapEnv := env
		snapEnv.DB = snapshotQueryer{Queryer: queryer}
		return read(&Snapshot{env: snapEnv})
	})
}

// Env returns the snapshot's Env bound to the read-only repeatable-read queryer.
func (s *Snapshot) Env() Env {
	return s.env
}

// DeltaTargets returns every delta-active scope observed in the snapshot,
// issuing TargetsQuery at most once per Snapshot.
func (s *Snapshot) DeltaTargets(ctx context.Context) ([]Target, error) {
	if s.targetsRead {
		return s.targets, nil
	}
	targets, err := ReadTargets(ctx, s.env.DB)
	if err != nil {
		return nil, err
	}
	s.targets, s.targetsRead = targets, true
	return targets, nil
}

type snapshotQueryer struct{ db.Queryer }

func (snapshotQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("delta overlay read snapshot is read-only")
}

func (q snapshotQueryer) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return nestedTransaction{snapshotQueryer: q}, nil
}

type nestedTransaction struct{ snapshotQueryer }

func (nestedTransaction) Commit() error   { return nil }
func (nestedTransaction) Rollback() error { return nil }

// LegacyBaseRequest is one legacy cumulative delta whose base full generation
// resolves at its union-base commit.
type LegacyBaseRequest struct {
	// ScopeID is the ingestion scope identifier.
	ScopeID string
	// GenerationID is the delta generation identifier.
	GenerationID string
	// Commits holds the delta's baseline and union-base commits.
	Commits deltachain.Commits
}

// LegacyBaseResolution is one request's outcome: the base generation ID, or
// the fail-closed refusal when the base is missing, pruned, or unconfirmed.
type LegacyBaseResolution struct {
	// BaseID is the resolved full base generation identifier.
	BaseID string
	// Refused is non-nil when the base is missing, pruned, or unconfirmed.
	Refused *projector.DeltaBaseMissingError
	// ProbeErr holds the retention-probe error when a superseded probe failed.
	ProbeErr error
}

// ResolveLegacyBases resolves every request's base by the union-base rule in
// at most two statements regardless of request count: one base lookup, then
// one retention probe over superseded bases. Scope IDs must be distinct.
func ResolveLegacyBases(ctx context.Context, env Env, requests []LegacyBaseRequest) (map[string]LegacyBaseResolution, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	resolved := make(map[string]LegacyBaseResolution, len(requests))
	if len(requests) == 0 {
		return resolved, nil
	}
	scopeIDs := make([]string, 0, len(requests))
	commitSHAs := make([]string, 0, len(requests))
	for _, request := range requests {
		if _, dup := resolved[request.ScopeID]; dup {
			return nil, fmt.Errorf("resolve delta union base: scope %q requested twice", request.ScopeID)
		}
		resolved[request.ScopeID] = LegacyBaseResolution{}
		scopeIDs = append(scopeIDs, request.ScopeID)
		commitSHAs = append(commitSHAs, request.Commits.UnionBase)
	}
	bases, err := deltachain.ReadBases(ctx, env.DB, scopeIDs, commitSHAs)
	if err != nil {
		return nil, err
	}
	var superseded []LegacyBaseRequest
	for _, request := range requests {
		base := bases[request.ScopeID]
		if base.ID == "" {
			resolved[request.ScopeID] = LegacyBaseResolution{Refused: deltachain.BaseMissing(request.ScopeID, request.GenerationID, request.Commits)}
			continue
		}
		resolved[request.ScopeID] = LegacyBaseResolution{BaseID: base.ID}
		if base.Status == "superseded" {
			superseded = append(superseded, request)
		}
	}
	if len(superseded) == 0 {
		return resolved, nil
	}
	pruned, err := deltaUnionBasesPruned(ctx, env.DB, superseded, resolved)
	for _, request := range superseded {
		if err == nil && !pruned[request.ScopeID] {
			continue
		}
		if err != nil && env.Logger != nil {
			env.Logger.DebugContext(ctx, "delta union retention probe failed; refusing closed",
				log.ScopeID(request.ScopeID),
				slog.String("generation_id", request.GenerationID),
				slog.Any("probe_error", err))
		}
		resolved[request.ScopeID] = LegacyBaseResolution{
			Refused:  deltachain.BaseMissing(request.ScopeID, request.GenerationID, request.Commits),
			ProbeErr: err,
		}
	}
	return resolved, nil
}

func deltaUnionBasesPruned(
	ctx context.Context,
	queryer db.Queryer,
	superseded []LegacyBaseRequest,
	resolved map[string]LegacyBaseResolution,
) (map[string]bool, error) {
	scopeHashes := make([]string, 0, len(superseded))
	generationHashes := make([]string, 0, len(superseded))
	scopeByHash := make(map[string]string, len(superseded))
	for _, request := range superseded {
		scopeHash := deltachain.RetentionHashID("scope", request.ScopeID)
		scopeHashes = append(scopeHashes, scopeHash)
		generationHashes = append(generationHashes, deltachain.RetentionHashID("generation", resolved[request.ScopeID].BaseID))
		scopeByHash[scopeHash] = request.ScopeID
	}
	return deltachain.ReadBasesPruned(ctx, queryer, scopeHashes, generationHashes, scopeByHash)
}
