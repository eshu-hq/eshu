// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceevidence

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// WorkloadCandidateStore serves the workload candidate precondition probe and
// projected scope-local candidate and overlay-environment file reads over the
// shared query surface.
type WorkloadCandidateStore struct {
	database db.Queryer
}

// NewWorkloadCandidateStore constructs a read-only workload candidate store
// over the shared query surface.
func NewWorkloadCandidateStore(database db.Queryer) WorkloadCandidateStore {
	return WorkloadCandidateStore{database: database}
}

// workloadCandidatePreconditionQuery reports whether one scope generation
// holds the preconditions candidate extraction needs: a repository fact
// carrying graph identity joined to a file fact whose parsed payload holds a
// signal VALUE extraction reads (#9697, value-aware since #9986). It
// transfers a single boolean — no envelopes, no payloads — so the workload
// projection input loader can shed its bulk scope-local load when the
// generation may hold candidates and the resolution fence is closed.
//
// The predicate mirrors ExtractWorkloadCandidates (reducer/candidate_loader.go)
// as a superset: repository identity (graph_id and name), file-to-repo join
// on repo_id, a parsed_file_data object, and then one of
//
//   - the Jenkinsfile path convention (trimmed, case-folded relative_path),
//   - a non-empty list in an array-bucket key (k8s_resources, ArgoCD,
//     dockerfile_stages, pipeline_calls, compose, CloudFormation),
//   - a present, non-null, non-blank chart_type, or
//   - an artifact_type of docker_compose or github_actions_workflow.
//
// Parsers write every signal key on every file as JSON null or an empty list
// when the file holds no such evidence, so key existence alone was true for
// every file-bearing scope on QA. The language and path gates extraction adds
// to some signals are deliberately not repeated: dropping a gate only makes
// the probe answer true more often, never false for a generation that yields
// a candidate. A true answer for a candidate-free generation can defer it,
// non-counting, until its own relationship generation activates or its
// producer reaches a terminal state; it can never count, because the pre-gate
// returns nil on a counting verdict and the post-load gate decides on real
// candidates. The differential live test
// proves that direction against ExtractWorkloadCandidates on the same
// payloads. Tombstones are intentionally NOT filtered: the scope-local kind
// loads hand tombstoned envelopes to extraction, so the probe sees the same
// input.
//
// Every key travels in a bound text[] parameter derived from
// factload.WorkloadCandidate*Keys, so no key text is interpolated into the
// SQL (#9986: the original interpolation wrote '{'k','k2'}' and PostgreSQL
// rejected every execution with SQLSTATE 42601).
//
// Performance: two index-friendly equality partitions (scope_id,
// generation_id, fact_kind) and an EXISTS that stops at the first joined
// pair. The file side reads repo_id, relative_path, and parsed_file_data
// through ONE jsonb_to_record call: each separate payload->>'key' on a
// TOASTed payload decompresses it again, which tripled the per-row cost on a
// 300,000-file scope. jsonb_to_record needs an object payload, which every
// file fact has by construction (the envelope payload is a map). A false
// answer must test every file of the generation, so its cost is linear in
// the file count (#9986).
func workloadCandidatePreconditionQuery() string {
	return workloadCandidatePreconditionSQL
}

// probeGoSpace matches one character strings.TrimSpace removes
// (unicode.IsSpace), so the blank and token tests agree with extraction on
// padded values.
const probeGoSpace = `[\u0009-\u000d\u0020\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]`

// probeGoTrimPattern removes the leading and trailing characters
// strings.TrimSpace removes. Extraction compares the trimmed repo_id of a file
// fact with the trimmed graph_id of the repository fact, so the join accepts
// the trimmed comparison too; the exact comparison stays first so the common
// case never runs the regular expression.
const probeGoTrimPattern = `'^` + probeGoSpace + `+|` + probeGoSpace + `+$'`

// workloadCandidatePreconditionSQL is the probe statement: $1 scope, $2
// generation, $3 every signal key (cheap key-existence prefilter), $4 the
// array-bucket keys, $5 the presence keys, $6 the token keys (see
// workloadCandidatePreconditionQuery).
const workloadCandidatePreconditionSQL = `SELECT EXISTS (
  SELECT 1
  FROM fact_records AS repo
  WHERE repo.scope_id = $1
    AND repo.generation_id = $2
    AND (repo.domain_family = 'code' OR repo.domain_family IS NULL)
    AND repo.fact_kind = 'repository'
    AND repo.payload->>'graph_id' <> ''
    AND repo.payload->>'name' <> ''
    AND EXISTS (
      SELECT 1
      FROM fact_records AS f
      CROSS JOIN LATERAL jsonb_to_record(f.payload) AS x(repo_id text, relative_path text, parsed_file_data jsonb)
      WHERE f.scope_id = $1
        AND f.generation_id = $2
        AND (f.domain_family = 'code' OR f.domain_family IS NULL)
        AND f.fact_kind = 'file'
        AND (
          x.repo_id = repo.payload->>'graph_id'
          OR regexp_replace(x.repo_id, ` + probeGoTrimPattern + `, '', 'g')
           = regexp_replace(repo.payload->>'graph_id', ` + probeGoTrimPattern + `, '', 'g')
        )
        AND jsonb_typeof(x.parsed_file_data) = 'object'
        AND (
          x.relative_path ~ '^` + probeGoSpace + `*[jJ][eE][nN][kK\u212a][iI][nN][sS\u017f][fF][iI][lL][eE]` + probeGoSpace + `*$'
          OR (
            x.parsed_file_data ?| $3::text[]
            AND (
              EXISTS (
                SELECT 1 FROM unnest($4::text[]) AS k(key)
                WHERE jsonb_typeof(x.parsed_file_data->k.key) = 'array' AND x.parsed_file_data->k.key <> '[]'::jsonb
              )
              OR EXISTS (
                SELECT 1 FROM unnest($5::text[]) AS k(key)
                WHERE jsonb_typeof(x.parsed_file_data->k.key) <> 'null'
                  AND NOT (
                    jsonb_typeof(x.parsed_file_data->k.key) = 'string'
                    AND x.parsed_file_data->>k.key ~ '^` + probeGoSpace + `*(<nil>)?` + probeGoSpace + `*$'
                  )
              )
              OR EXISTS (
                SELECT 1 FROM unnest($6::text[]) AS k(key)
                WHERE jsonb_typeof(x.parsed_file_data->k.key) = 'string'
                  AND x.parsed_file_data->>k.key ~ '^` + probeGoSpace + `*(docker_compose|github_actions_workflow)` + probeGoSpace + `*$'
              )
            )
          )
        )
    )
)`

// ScopeMayHoldWorkloadCandidates implements
// factload.WorkloadCandidateProbe for the workload projection input
// loader's bulk-load pre-gate (#9697).
func (s WorkloadCandidateStore) ScopeMayHoldWorkloadCandidates(
	ctx context.Context,
	scopeID string,
	generationID string,
) (bool, error) {
	if s.database == nil {
		return false, fmt.Errorf("fact store database is required")
	}

	rows, err := s.database.QueryContext(
		ctx,
		workloadCandidatePreconditionQuery(),
		scopeID,
		generationID,
		array.StringArray(factload.WorkloadCandidateSignalKeys),
		array.StringArray(factload.WorkloadCandidateArrayBucketKeys),
		array.StringArray(factload.WorkloadCandidatePresenceKeys),
		array.StringArray(factload.WorkloadCandidateTokenKeys),
	)
	if err != nil {
		return false, fmt.Errorf("probe workload candidate precondition: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		return false, fmt.Errorf("probe workload candidate precondition: no rows returned")
	}
	var mayHold bool
	if err := rows.Scan(&mayHold); err != nil {
		return false, fmt.Errorf("probe workload candidate precondition scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("probe workload candidate precondition rows: %w", err)
	}
	return mayHold, nil
}

const projectedCodeFactBaseColumnsSQL = `
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
    collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
    source_uri, source_record_id, observed_at, is_tombstone, payload`

const projectedCodeFactSelectColsSQL = `
SELECT
    f.fact_id, f.scope_id, f.generation_id, f.fact_kind, f.stable_fact_key,
    f.schema_version, f.collector_kind, f.fencing_token, f.source_confidence,
    f.source_system, f.source_fact_key, COALESCE(f.source_uri, ''),
    COALESCE(f.source_record_id, ''), f.observed_at, f.is_tombstone,`

// workloadCandidateProjectedSelectPrefixSQL narrows valid "file" payloads in
// PostgreSQL to the exact fields ExtractWorkloadCandidates and
// extractAPIEndpointSignals read (#13003). A single-detoast lateral projection
// (SELECT f.payload #> '{}' AS payload OFFSET 0) ensures each TOASTed payload
// is read and decompressed once before jsonb_typeof and jsonb_to_record run;
// "repository" facts pass through verbatim, and projected object "file" facts
// strip null object fields via jsonb_strip_nulls.
const workloadCandidateProjectedSelectPrefixSQL = projectedCodeFactSelectColsSQL + `
    CASE
        WHEN f.fact_kind = 'file' AND jsonb_typeof(d.payload) = 'object'
        THEN jsonb_strip_nulls(jsonb_build_object(
            'repo_id', top.repo_id,
            'relative_path', top.relative_path,
            'language', top.language,
            'parsed_file_data', CASE
                WHEN jsonb_typeof(top.parsed_file_data) = 'object'
                THEN jsonb_strip_nulls(jsonb_build_object(
                    'k8s_resources', pfd.k8s_resources,
                    'argocd_applications', pfd.argocd_applications,
                    'argocd_applicationsets', pfd.argocd_applicationsets,
                    'kustomize_overlays', pfd.kustomize_overlays,
                    'chart_type', pfd.chart_type,
                    'dockerfile_stages', pfd.dockerfile_stages,
                    'artifact_type', pfd.artifact_type,
                    'docker_compose_services', pfd.docker_compose_services,
                    'cloudformation_resources', pfd.cloudformation_resources,
                    'cloudformation_parameters', pfd.cloudformation_parameters,
                    'cloudformation_outputs', pfd.cloudformation_outputs,
                    'cloudformation_cross_stack_imports', pfd.cloudformation_cross_stack_imports,
                    'cloudformation_cross_stack_exports', pfd.cloudformation_cross_stack_exports,
                    'pipeline_calls', pfd.pipeline_calls,
                    'framework_semantics', pfd.framework_semantics,
                    'source', pfd.source
                ))
                ELSE top.parsed_file_data
            END
        ))
        ELSE d.payload
    END
FROM (`

const workloadCandidateProjectedJoinSuffixSQL = `) AS f
CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN f.fact_kind = 'file' AND jsonb_typeof(d.payload) = 'object' THEN d.payload ELSE NULL END
) AS top(repo_id jsonb, relative_path jsonb, language jsonb, parsed_file_data jsonb)
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN jsonb_typeof(top.parsed_file_data) = 'object' THEN top.parsed_file_data ELSE NULL END
) AS pfd(
    k8s_resources jsonb, argocd_applications jsonb, argocd_applicationsets jsonb,
    kustomize_overlays jsonb, chart_type jsonb, dockerfile_stages jsonb,
    artifact_type jsonb, docker_compose_services jsonb, cloudformation_resources jsonb,
    cloudformation_parameters jsonb, cloudformation_outputs jsonb,
    cloudformation_cross_stack_imports jsonb, cloudformation_cross_stack_exports jsonb,
    pipeline_calls jsonb, framework_semantics jsonb, source jsonb
)
ORDER BY f.observed_at ASC, f.fact_id ASC
`

// All projected statements carry (domain_family = 'code' OR domain_family IS NULL)
// so post-524 partitioned schemas statically prune to fact_records_code while
// pre-524 unpartitioned tables keep reading nullable rows during backfill.
const listScopeWorkloadCandidateFactsFirstPageQuery = workloadCandidateProjectedSelectPrefixSQL + `
    SELECT` + projectedCodeFactBaseColumnsSQL + `
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2
      AND (domain_family = 'code' OR domain_family IS NULL)
      AND fact_kind IN ('repository', 'file')
    ORDER BY observed_at ASC, fact_id ASC
    LIMIT $3
` + workloadCandidateProjectedJoinSuffixSQL

const listScopeWorkloadCandidateTailKeysQuery = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2
  AND (domain_family = 'code' OR domain_family IS NULL)
  AND fact_kind IN ('repository', 'file')
  AND (observed_at, fact_id) > ($3::timestamptz, $4::text)
ORDER BY observed_at ASC, fact_id ASC
`

// HydrateScopeWorkloadCandidateFactsByIDsQuery hydrates one chunk of projected
// workload-candidate facts by fact_id within a scope generation.
const HydrateScopeWorkloadCandidateFactsByIDsQuery = workloadCandidateProjectedSelectPrefixSQL + `
    SELECT` + projectedCodeFactBaseColumnsSQL + `
    FROM fact_records
    WHERE (domain_family = 'code' OR domain_family IS NULL)
      AND fact_id = ANY($1::text[]) AND (scope_id || '') = $2 AND (generation_id || '') = $3
` + workloadCandidateProjectedJoinSuffixSQL

// overlayEnvironmentProjectedSelectPrefixSQL narrows valid "file" payloads in
// PostgreSQL to the fields ExtractOverlayEnvironmentsFromEnvelopes reads (#13003):
// repo_id, relative_path, and parsed_file_data->{argocd_applications,
// argocd_applicationsets, kustomize_overlays}, using the same single-detoast
// lateral projection (SELECT f.payload #> '{}' AS payload OFFSET 0).
const overlayEnvironmentProjectedSelectPrefixSQL = projectedCodeFactSelectColsSQL + `
    CASE
        WHEN f.fact_kind = 'file' AND jsonb_typeof(d.payload) = 'object'
        THEN jsonb_strip_nulls(jsonb_build_object(
            'repo_id', top.repo_id,
            'relative_path', top.relative_path,
            'parsed_file_data', CASE
                WHEN jsonb_typeof(top.parsed_file_data) = 'object'
                THEN jsonb_strip_nulls(jsonb_build_object(
                    'argocd_applications', pfd.argocd_applications,
                    'argocd_applicationsets', pfd.argocd_applicationsets,
                    'kustomize_overlays', pfd.kustomize_overlays
                ))
                ELSE top.parsed_file_data
            END
        ))
        ELSE d.payload
    END
FROM (`

const overlayEnvironmentProjectedJoinSuffixSQL = `) AS f
CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN f.fact_kind = 'file' AND jsonb_typeof(d.payload) = 'object' THEN d.payload ELSE NULL END
) AS top(repo_id jsonb, relative_path jsonb, parsed_file_data jsonb)
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN jsonb_typeof(top.parsed_file_data) = 'object' THEN top.parsed_file_data ELSE NULL END
) AS pfd(argocd_applications jsonb, argocd_applicationsets jsonb, kustomize_overlays jsonb)
ORDER BY f.observed_at ASC, f.fact_id ASC
`

const listScopeOverlayEnvironmentFileFactsFirstPageQuery = overlayEnvironmentProjectedSelectPrefixSQL + `
    SELECT` + projectedCodeFactBaseColumnsSQL + `
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2
      AND (domain_family = 'code' OR domain_family IS NULL)
      AND fact_kind = 'file'
    ORDER BY observed_at ASC, fact_id ASC
    LIMIT $3
` + overlayEnvironmentProjectedJoinSuffixSQL

const listScopeOverlayEnvironmentFileTailKeysQuery = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2
  AND (domain_family = 'code' OR domain_family IS NULL)
  AND fact_kind = 'file'
  AND (observed_at, fact_id) > ($3::timestamptz, $4::text)
ORDER BY observed_at ASC, fact_id ASC
`

// HydrateScopeOverlayEnvironmentFileFactsByIDsQuery hydrates one chunk of
// projected overlay-environment file facts by fact_id within a scope generation.
const HydrateScopeOverlayEnvironmentFileFactsByIDsQuery = overlayEnvironmentProjectedSelectPrefixSQL + `
    SELECT` + projectedCodeFactBaseColumnsSQL + `
    FROM fact_records
    WHERE (domain_family = 'code' OR domain_family IS NULL)
      AND fact_id = ANY($1::text[]) AND (scope_id || '') = $2 AND (generation_id || '') = $3
` + overlayEnvironmentProjectedJoinSuffixSQL

type projectedScopeFactQueries struct {
	label          string
	firstPageQuery string
	tailKeysQuery  string
	hydrateQuery   string
}

var (
	workloadCandidateFactQueries = projectedScopeFactQueries{
		label:          "scope workload candidate facts",
		firstPageQuery: listScopeWorkloadCandidateFactsFirstPageQuery,
		tailKeysQuery:  listScopeWorkloadCandidateTailKeysQuery,
		hydrateQuery:   HydrateScopeWorkloadCandidateFactsByIDsQuery,
	}
	overlayEnvironmentFileFactQueries = projectedScopeFactQueries{
		label:          "scope overlay environment file facts",
		firstPageQuery: listScopeOverlayEnvironmentFileFactsFirstPageQuery,
		tailKeysQuery:  listScopeOverlayEnvironmentFileTailKeysQuery,
		hydrateQuery:   HydrateScopeOverlayEnvironmentFileFactsByIDsQuery,
	}
)

// ListScopeWorkloadCandidateFacts loads one scope generation's "repository"
// facts verbatim and its "file" facts projected in SQL to the exact fields
// ExtractWorkloadCandidates and extractAPIEndpointSignals read (#13003).
func (s WorkloadCandidateStore) ListScopeWorkloadCandidateFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return s.listScopeProjectedCodeFacts(ctx, scopeID, generationID, pgshared.ListFactsByKindPageSize, workloadCandidateFactQueries)
}

// ListScopeOverlayEnvironmentFileFacts loads one scope generation's "file"
// facts projected in SQL to repo_id, relative_path, and the three
// parsed_file_data namespace buckets ExtractOverlayEnvironmentsFromEnvelopes
// reads (#13003).
func (s WorkloadCandidateStore) ListScopeOverlayEnvironmentFileFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return s.listScopeProjectedCodeFacts(ctx, scopeID, generationID, pgshared.ListFactsByKindPageSize, overlayEnvironmentFileFactQueries)
}

func (s WorkloadCandidateStore) listScopeProjectedCodeFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
	pageSize int,
	queries projectedScopeFactQueries,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return nil, nil
	}
	if pageSize <= 0 {
		pageSize = pgshared.ListFactsByKindPageSize
	}

	firstPage, err := s.queryProjectedCodeFactsPage(ctx, queries.label, queries.firstPageQuery, pageSize, scopeID, generationID, pageSize)
	if err != nil {
		return nil, err
	}
	if len(firstPage) < pageSize {
		return firstPage, nil
	}

	last := firstPage[len(firstPage)-1]
	tailIDs, err := s.queryProjectedCodeFactTailKeys(ctx, queries.label, queries.tailKeysQuery, scopeID, generationID, last.ObservedAt.UTC(), last.FactID)
	if err != nil {
		return nil, err
	}
	if len(tailIDs) == 0 {
		return firstPage, nil
	}

	loaded := slices.Clone(firstPage)
	for start := 0; start < len(tailIDs); start += pageSize {
		end := min(start+pageSize, len(tailIDs))
		chunkIDs := tailIDs[start:end]
		chunk, err := s.queryProjectedCodeFactsPage(ctx, queries.label, queries.hydrateQuery, len(chunkIDs), chunkIDs, scopeID, generationID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, chunk...)
	}
	return loaded, nil
}

func (s WorkloadCandidateStore) queryProjectedCodeFactsPage(
	ctx context.Context,
	label string,
	query string,
	capacity int,
	args ...any,
) ([]facts.Envelope, error) {
	rows, err := s.database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", label, err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, capacity)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list %s: %w", label, scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %s: %w", label, err)
	}
	return loaded, nil
}

func (s WorkloadCandidateStore) queryProjectedCodeFactTailKeys(
	ctx context.Context,
	label string,
	query string,
	scopeID string,
	generationID string,
	afterObservedAt time.Time,
	afterFactID string,
) ([]string, error) {
	rows, err := s.database.QueryContext(ctx, query, scopeID, generationID, afterObservedAt.UTC(), afterFactID)
	if err != nil {
		return nil, fmt.Errorf("list %s tail keys: %w", label, err)
	}
	defer func() { _ = rows.Close() }()

	var factIDs []string
	for rows.Next() {
		var factID string
		if scanErr := rows.Scan(&factID); scanErr != nil {
			return nil, fmt.Errorf("list %s tail keys: %w", label, scanErr)
		}
		factIDs = append(factIDs, factID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %s tail keys: %w", label, err)
	}
	return factIDs, nil
}
