// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// Closed read labels for eshu_dp_terraform_backend_canonical_read_duration_seconds
// (#8875 observational sensor). One label per adapter owning the migration-273
// hot arm: the canonical ownership read and the filtered discovery read.
const (
	terraformBackendReadCanonical = "canonical"
	terraformBackendReadFiltered  = "filtered"
)

// Closed caller labels for eshu_dp_terraform_backend_canonical_read_duration_seconds
// (#10102 caller dimension). One label per production service wiring a reader:
// set Caller on the query, fact-reader, or drift-overlay struct at the wiring
// site. Reads that never set Caller (tests, bare helpers) report unknown.
const (
	TerraformBackendCallerAPI                 = "api"
	TerraformBackendCallerWorkflowCoordinator = "workflow-coordinator"
	TerraformBackendCallerReducer             = "reducer"
	TerraformBackendCallerIngester            = "ingester"
	TerraformBackendCallerBootstrapIndex      = "bootstrap-index"
	TerraformBackendCallerProjector           = "projector"
	TerraformBackendCallerUnknown             = "unknown"
)

// normalizeTerraformBackendCaller folds a caller into the closed caller
// vocabulary. Anything outside the closed set — including "" and arbitrary
// raw strings — maps to TerraformBackendCallerUnknown, so unbounded caller
// values can never reach the histogram as a label.
func normalizeTerraformBackendCaller(caller string) string {
	trimmed := strings.TrimSpace(caller)
	switch trimmed {
	case TerraformBackendCallerAPI,
		TerraformBackendCallerWorkflowCoordinator,
		TerraformBackendCallerReducer,
		TerraformBackendCallerIngester,
		TerraformBackendCallerBootstrapIndex,
		TerraformBackendCallerProjector,
		TerraformBackendCallerUnknown:
		return trimmed
	default:
		return TerraformBackendCallerUnknown
	}
}

// Bounded outcomes for eshu_dp_terraform_backend_canonical_read_duration_seconds.
const (
	terraformBackendReadOutcomeSuccess = "success"
	terraformBackendReadOutcomeError   = "error"
)

// recordBackendRead adds one sample to
// eshu_dp_terraform_backend_canonical_read_duration_seconds. A nil Instruments
// (or an Instruments without the histogram) records nothing, so unit fakes and
// callers that do not thread telemetry stay behavior-identical. The caller is
// normalized to the closed vocabulary before emission, so raw caller strings
// never reach the histogram.
func recordBackendRead(ctx context.Context, inst *telemetry.Instruments, read, caller string, start time.Time, failed bool) {
	if inst == nil || inst.TerraformBackendCanonicalReadDuration == nil {
		return
	}
	outcome := terraformBackendReadOutcomeSuccess
	if failed {
		outcome = terraformBackendReadOutcomeError
	}
	inst.TerraformBackendCanonicalReadDuration.Record(ctx, time.Since(start).Seconds(),
		metric.WithAttributes(telemetry.AttrRead(read), telemetry.AttrCaller(normalizeTerraformBackendCaller(caller)), telemetry.AttrOutcome(outcome)))
}

// listTerraformBackendCanonicalRowsQuery returns one row per terraform_backends
// fact emitted into a sealed repo_snapshot generation. The adapter decodes the
// JSON array in Go, converts each entry into a coretfstate.StateKey via the
// shared parser-fact helper, and filters in-memory by the requested
// (backend_kind, locator_hash) pair.
//
// The SQL deliberately does NOT filter by repo_id; the resolver call site does
// not know the owning repo yet — discovering it is the whole point.
//
// The HCL parser's base payload (parser.go:110) always emits an empty
// terraform_backends array for every parsed file, so jsonb_typeof alone does
// NOT prune the scan. The array-length filter is the load-bearing predicate:
// it restricts the row set to files that actually contain a
// `terraform { backend "<kind>" {} }` block — typically one or two files per
// Terraform repo, often zero. Without it the adapter decodes every HCL file
// fact across every active repo.
//
// The CASE expression provides both the type guard and the length filter
// in one predicate. Postgres does NOT guarantee short-circuit evaluation
// of AND predicates — the planner can evaluate jsonb_array_length before
// any standalone jsonb_typeof guard, raising "cannot get array length of
// a scalar" (SQLSTATE 22023) on rows whose path value is jsonb null or
// any other scalar. CASE branch evaluation IS guaranteed not to evaluate
// non-matching arms (PostgreSQL docs: "expressions in a CASE expression
// are not evaluated unless required"), so the CASE alone safely emits 0
// for non-array values and the real length for arrays. Adding a separate
// `jsonb_typeof = 'array'` predicate next to this CASE would be redundant
// and would re-evaluate the type check per row. Regression test:
// TestPostgresTerraformBackendQuerySurvivesNullTerraformBackendsPath.
const listTerraformBackendCanonicalRowsQuery = `
WITH backend_generations AS MATERIALIZED (
    SELECT DISTINCT
        fact.payload->>'repo_id' AS repo_id,
        fact.scope_id,
        fact.generation_id
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
     AND scope.collector_kind = 'git'
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'file'
      AND fact.source_system = 'git'
      AND generation.status = 'active'
      AND CASE
            WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
            THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_backends')
            ELSE 0
          END > 0
      AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
),
-- repo_local_paths resolves exactly one repository-fact row per
-- (scope_id, generation_id, repo_id): DISTINCT ON with that composite key
-- plus ORDER BY observed_at DESC, fact_id DESC picks the latest row,
-- mirroring the same latest-wins convention listTerraformBackendFactsQuery's
-- active_repositories CTE already uses (backend_queries.go). Without
-- the repo_id key here, a scope/generation carrying more than one distinct
-- repo_id (which is exactly the shape backend_generations' own DISTINCT
-- exists to handle) could join a DIFFERENT repo's checkout root onto this
-- one's backend rows; without the DISTINCT ON, more than one repository fact
-- per (scope_id, generation_id, repo_id) -- a real shape after re-collection
-- or retries -- would fan the outer JOIN out to duplicate backend rows via
-- mergeTerraformBackendFactContext's append semantics, corrupting even the
-- pre-existing s3 candidate path. Both were caught by review before this
-- landed; see issue #5594.
--
-- The CTE is explicitly AS MATERIALIZED and joins against distinct
-- (scope_id, generation_id) pairs from materialized backend_generations so
-- fact_records_scope_generation_idx seeks only the target generations instead
-- of walking every historical generation of each scope (#11901) while avoiding
-- multi-repo row multiplication before DISTINCT ON. backend_with_path then
-- pre-joins repo_local_paths onto backend_generations before the outer
-- fact_records arm so repo_local_paths is never rescanned per outer file row
-- (#8875, #11901).
repo_local_paths AS MATERIALIZED (
    SELECT DISTINCT ON (repository.scope_id, repository.generation_id, repository.payload->>'repo_id')
        repository.scope_id,
        repository.generation_id,
        repository.payload->>'repo_id' AS repo_id,
        COALESCE(repository.payload->>'local_path', repository.source_uri, '') AS repo_local_path
    FROM (
        SELECT DISTINCT scope_id, generation_id
        FROM backend_generations
    ) AS bg
    JOIN fact_records AS repository
      ON repository.scope_id = bg.scope_id
     AND repository.generation_id = bg.generation_id
    WHERE repository.fact_kind = 'repository'
      AND repository.source_system = 'git'
      AND (repository.domain_family = 'code' OR repository.domain_family IS NULL)
    ORDER BY
        repository.scope_id,
        repository.generation_id,
        repository.payload->>'repo_id',
        repository.observed_at DESC,
        repository.fact_id DESC
),
backend_with_path AS MATERIALIZED (
    SELECT
        backend.repo_id,
        backend.scope_id,
        backend.generation_id,
        COALESCE(repo_local_paths.repo_local_path, '') AS repo_local_path
    FROM backend_generations AS backend
    LEFT JOIN repo_local_paths
      ON repo_local_paths.scope_id = backend.scope_id
     AND repo_local_paths.generation_id = backend.generation_id
     AND repo_local_paths.repo_id = backend.repo_id
)
SELECT
    backend.repo_id                                           AS repo_id,
    fact.scope_id                                             AS scope_id,
    fact.generation_id                                        AS generation_id,
    fact.observed_at                                          AS observed_at,
    backend.repo_local_path                                   AS repo_local_path,
    jsonb_build_object(
        'terraform_backends', COALESCE(pfd.terraform_backends, '[]'::jsonb),
        'terraform_variables', COALESCE(pfd.terraform_variables, '[]'::jsonb),
        'terraform_locals', COALESCE(pfd.terraform_locals, '[]'::jsonb)
    )                                                         AS terraform_backend_context
FROM backend_with_path AS backend
JOIN fact_records AS fact
  ON fact.scope_id = backend.scope_id
 AND fact.generation_id = backend.generation_id
 AND fact.payload->>'repo_id' = backend.repo_id
CROSS JOIN LATERAL (SELECT fact.payload #> '{}' AS payload OFFSET 0) AS detoasted
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN jsonb_typeof(detoasted.payload) = 'object' THEN detoasted.payload ELSE NULL END
) AS top(parsed_file_data jsonb)
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN jsonb_typeof(top.parsed_file_data) = 'object' THEN top.parsed_file_data ELSE NULL END
) AS pfd(terraform_backends jsonb, terraform_variables jsonb, terraform_locals jsonb)
WHERE fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND (
      CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_backends')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_variables') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_variables')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_locals') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_locals')
        ELSE 0
      END
  ) > 0
  AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
ORDER BY backend.repo_id ASC, fact.scope_id ASC, fact.generation_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// PostgresTerraformBackendQuery answers
// tfstatebackend.TerraformBackendQuery from durable parser facts. The adapter
// reads terraform_backends rows out of fact_records, recomputes each row's
// safe locator hash with coretfstate.ScopeLocatorHash, and returns every
// row whose composite (backend_kind, locator_hash) matches the caller. The
// adapter never deduplicates owners: the resolver depends on seeing every
// matching repo so it can return ErrAmbiguousBackendOwner when more than one
// claims the same composite key.
//
// The hash MUST be the version-agnostic ScopeLocatorHash, not the per-version
// LocatorHash. The caller-supplied locatorHash is parsed out of a
// state-snapshot scope ID built by scope.NewTerraformStateSnapshotScope,
// which is intentionally version-agnostic; using LocatorHash here would
// silently reject every drift candidate (issue #203).
type PostgresTerraformBackendQuery struct {
	DB db.Queryer
	// Instruments feeds eshu_dp_terraform_backend_canonical_read_duration_seconds
	// (#8875 observational sensor). Nil-safe: a nil Instruments records no
	// sample and the read behaves exactly as before.
	Instruments *telemetry.Instruments
	// Caller names the service that wired this query for the #10102 caller
	// dimension. It MUST be one of the closed TerraformBackendCaller*
	// constants; anything else (including the zero value) is reported as
	// unknown at emission time.
	Caller string
}

// ListTerraformBackendsByLocator returns every sealed config-side
// terraform_backend row whose (backend_kind, locator_hash) matches the input.
// The locator hash on each row mirrors coretfstate.ScopeLocatorHash
// applied to the parser-side backend block (BackendKind + Locator only,
// version-agnostic). The state side hashes the locator the same way when
// scope.NewTerraformStateSnapshotScope builds the durable scope ID, so the
// join is hash-stable across config and state sources.
//
// The method returns:
//
//   - ([], nil) when no row matches (let the resolver translate to
//     ErrNoConfigRepoOwnsBackend).
//   - All matching rows including duplicates across repos (let the resolver
//     translate to ErrAmbiguousBackendOwner when len(unique RepoID) > 1).
//
// Blank inputs are rejected as errors; the resolver already trims and
// validates before calling, but the adapter enforces the same contract to
// keep accidental empty scans out of fact_records.
var _ tfstatebackend.BatchTerraformBackendQuery = PostgresTerraformBackendQuery{}

func (q PostgresTerraformBackendQuery) ListTerraformBackendsByLocator(
	ctx context.Context,
	backendKind string,
	locatorHash string,
) ([]tfstatebackend.TerraformBackendRow, error) {
	backendKind = strings.TrimSpace(backendKind)
	if backendKind == "" {
		return nil, fmt.Errorf("backend kind must not be blank")
	}
	locatorHash = strings.TrimSpace(locatorHash)
	if locatorHash == "" {
		return nil, fmt.Errorf("locator hash must not be blank")
	}
	key := tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}
	grouped, err := q.ListTerraformBackendsByLocators(ctx, []tfstatebackend.BackendLocatorKey{key})
	if err != nil {
		return nil, err
	}
	return grouped[key], nil
}

// ListTerraformBackendsByLocators scans the active canonical backend rows once
// and returns matches grouped by every requested (backend_kind, locator_hash).
func (q PostgresTerraformBackendQuery) ListTerraformBackendsByLocators(
	ctx context.Context,
	keys []tfstatebackend.BackendLocatorKey,
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	if q.DB == nil {
		return nil, fmt.Errorf("terraform backend canonical database is required")
	}
	keySet, err := normalizeBackendLocatorKeySet(keys)
	if err != nil {
		return nil, err
	}
	if len(keySet) == 0 {
		return map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{}, nil
	}

	// Blank inputs return above without a sample: they never reach SQL.
	start := time.Now()
	groups, err := q.loadCanonicalContextsWithVarInputs(ctx, true)
	if err != nil {
		recordBackendRead(ctx, q.Instruments, terraformBackendReadCanonical, q.Caller, start, true)
		return nil, err
	}

	out := make(map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, len(keySet))
	for _, group := range groups {
		candidates := terraformBackendCandidatesFromContext(group.repoID, group.repoLocalPath, group.context)
		appendMatchingBackendRowsByKeysFromCandidates(
			out, group.repoID, group.scopeID, group.generationID, group.observedAt, candidates, keySet,
		)
	}
	recordBackendRead(ctx, q.Instruments, terraformBackendReadCanonical, q.Caller, start, false)
	return out, nil
}

func normalizeBackendLocatorKeySet(keys []tfstatebackend.BackendLocatorKey) (map[tfstatebackend.BackendLocatorKey]struct{}, error) {
	keySet := make(map[tfstatebackend.BackendLocatorKey]struct{}, len(keys))
	for _, key := range keys {
		backendKind := strings.TrimSpace(key.BackendKind)
		if backendKind == "" {
			return nil, fmt.Errorf("backend kind must not be blank")
		}
		locatorHash := strings.TrimSpace(key.LocatorHash)
		if locatorHash == "" {
			return nil, fmt.Errorf("locator hash must not be blank")
		}
		keySet[tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}] = struct{}{}
	}
	return keySet, nil
}

// matchingBackendRowsFromCandidates filters discovery candidates for one
// exact backend locator key and projects them into canonical backend rows.
// Kept at line 327 to preserve the specs/baselines/go-deadcode-baseline.v1.txt line
// anchor for this test-only helper.
func matchingBackendRowsFromCandidates(
	repoID string,
	scopeID string,
	generationID string,
	observedAt time.Time,
	candidates []coretfstate.DiscoveryCandidate,
	backendKind string,
	locatorHash string,
) []tfstatebackend.TerraformBackendRow {
	key := tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}
	grouped := make(map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, 1)
	appendMatchingBackendRowsByKeysFromCandidates(
		grouped, repoID, scopeID, generationID, observedAt, candidates,
		map[tfstatebackend.BackendLocatorKey]struct{}{key: {}},
	)
	return grouped[key]
}

type terraformBackendCanonicalContextKey struct {
	repoID       string
	scopeID      string
	generationID string
}

type terraformBackendCanonicalContext struct {
	repoID        string
	scopeID       string
	generationID  string
	observedAt    time.Time
	repoLocalPath string
	context       terraformBackendFactContext
}

func appendMatchingBackendRowsByKeysFromCandidates(
	out map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow,
	repoID string,
	scopeID string,
	generationID string,
	observedAt time.Time,
	candidates []coretfstate.DiscoveryCandidate,
	keySet map[tfstatebackend.BackendLocatorKey]struct{},
) {
	for _, candidate := range candidates {
		gotKind := strings.TrimSpace(string(candidate.State.BackendKind))
		// Use ScopeLocatorHash, NOT LocatorHash, for the canonical join key (issue #203).
		gotHash := coretfstate.ScopeLocatorHash(candidate.State.BackendKind, candidate.State.Locator)
		key := tfstatebackend.BackendLocatorKey{BackendKind: gotKind, LocatorHash: gotHash}
		if _, wanted := keySet[key]; !wanted {
			continue
		}
		out[key] = append(out[key], tfstatebackend.TerraformBackendRow{
			RepoID:              strings.TrimSpace(repoID),
			ScopeID:             strings.TrimSpace(scopeID),
			CommitID:            strings.TrimSpace(generationID),
			CommitObservedAt:    observedAt.UTC(),
			BackendKind:         gotKind,
			LocatorHash:         gotHash,
			LocatorDefaulted:    candidate.LocatorDefaulted,
			BackendUID:          strings.TrimSpace(candidate.BackendUID),
			BackendRelativePath: strings.TrimSpace(candidate.ConfigRelativePath),
		})
	}
}
