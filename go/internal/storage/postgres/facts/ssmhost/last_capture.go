// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

// The SSM host collector emits no rows for a host whose capture is denied,
// stale, incomplete, deferred, or unchanged, so "the active generation has no
// rows" never means "the host has no applications" (eshu-hq/eshu#12589). The
// SQL below therefore serves each host stream's last complete capture.
//
// A stream is (scope, fact kind, partition, account, region, instance, source
// type). Its served generation is the scope's active generation when that
// holds a complete capture, else the newest superseded or completed generation
// that was activated and does. Failed and never-activated generations never
// serve, and a scope with no active generation serves nothing. An application
// capture is complete when its live rows carry exactly one non-blank
// capture_time; a platform capture is complete when it has a live row
// (conflicting platform content stays the consumer's verdict).
//
// Completeness is read from fact_records directly, never from the candidate
// rows: a name, package, or cursor predicate narrows which rows return, not
// which capture is current, so an application removed by a newer capture is
// never resurrected from an older one.
//
// Cost: one completeness probe per candidate stream when the host reported in
// the active generation, plus one per older generation walked while it stayed
// silent. Each probe is keyed by kind, instance, scope, and generation, the
// leading columns of fact_records_aws_ssm_host_instance_lookup_idx.
//
// Generation retention bounds the walk: a capture whose generation was pruned
// is gone.
const (
	// CandidateColumns is the select list a candidate query supplies to
	// LastCaptureSQLHead, with fact_records aliased as fact.
	CandidateColumns = `
	fact.fact_id,
	fact.scope_id,
	fact.generation_id,
	fact.fact_kind,
	fact.stable_fact_key,
	fact.schema_version,
	fact.collector_kind,
	fact.fencing_token,
	fact.source_confidence,
	fact.source_system,
	fact.source_fact_key,
	COALESCE(fact.source_uri, '') AS source_uri,
	COALESCE(fact.source_record_id, '') AS source_record_id,
	fact.observed_at,
	fact.is_tombstone,
	fact.payload`

	// LastCaptureSQLHead opens the candidate CTE. Follow it with a SELECT of
	// CandidateColumns over live SSM host rows, then LastCaptureSQLTail.
	LastCaptureSQLHead = `
WITH candidate AS MATERIALIZED (`

	// LastCaptureSQLTail resolves each candidate stream's last complete
	// capture and selects the candidate rows that belong to it. Callers
	// append ORDER BY candidate.fact_id and LIMIT.
	LastCaptureSQLTail = `
),
host_stream AS (
SELECT DISTINCT
	candidate.scope_id,
	candidate.fact_kind,
	COALESCE(candidate.payload->>'partition', '') AS partition,
	COALESCE(candidate.payload->>'account_id', '') AS account_id,
	COALESCE(candidate.payload->>'region', '') AS region,
	candidate.payload->>'instance_id' AS instance_id,
	COALESCE(candidate.payload->>'source_type', '') AS source_type
FROM candidate
),
latest AS MATERIALIZED (
SELECT
	stream.*,
	CASE WHEN EXISTS (` + completeCaptureProbe + `active.generation_id` + completeCaptureVerdict + `)
	THEN active.generation_id
	ELSE (
		SELECT generation.generation_id
		FROM scope_generations AS generation
		WHERE generation.scope_id = stream.scope_id
			AND generation.generation_id <> active.generation_id
			AND generation.status IN ('superseded', 'completed')
			AND generation.activated_at IS NOT NULL
			AND EXISTS (` + completeCaptureProbe + `generation.generation_id` + completeCaptureVerdict + `)
		ORDER BY generation.ingested_at DESC, generation.generation_id DESC
		LIMIT 1
	)
	END AS generation_id
FROM host_stream AS stream
INNER JOIN ingestion_scopes AS scope
	ON scope.scope_id = stream.scope_id
INNER JOIN scope_generations AS active
	ON active.scope_id = scope.scope_id
	AND active.generation_id = scope.active_generation_id
	AND active.status = 'active'
)
SELECT
	candidate.fact_id,
	candidate.scope_id,
	candidate.generation_id,
	candidate.fact_kind,
	candidate.stable_fact_key,
	candidate.schema_version,
	candidate.collector_kind,
	candidate.fencing_token,
	candidate.source_confidence,
	candidate.source_system,
	candidate.source_fact_key,
	candidate.source_uri,
	candidate.source_record_id,
	candidate.observed_at,
	candidate.is_tombstone,
	candidate.payload
FROM candidate
INNER JOIN latest
	ON latest.scope_id = candidate.scope_id
	AND latest.generation_id = candidate.generation_id
	AND latest.fact_kind = candidate.fact_kind
	AND latest.instance_id = candidate.payload->>'instance_id'
	AND latest.partition = COALESCE(candidate.payload->>'partition', '')
	AND latest.account_id = COALESCE(candidate.payload->>'account_id', '')
	AND latest.region = COALESCE(candidate.payload->>'region', '')
	AND latest.source_type = COALESCE(candidate.payload->>'source_type', '')`
)

// completeCaptureProbe and completeCaptureVerdict bracket the generation id of
// one stream's completeness probe. The literal kind list repeats the partial
// index predicate, which a join-bound fact_kind alone cannot prove.
const (
	completeCaptureProbe = `
		SELECT 1
		FROM fact_records AS member
		WHERE member.fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')
			AND member.fact_kind = stream.fact_kind
			AND member.payload->>'instance_id' = stream.instance_id
			AND member.scope_id = stream.scope_id
			AND member.is_tombstone = FALSE
			AND COALESCE(member.payload->>'partition', '') = stream.partition
			AND COALESCE(member.payload->>'account_id', '') = stream.account_id
			AND COALESCE(member.payload->>'region', '') = stream.region
			AND COALESCE(member.payload->>'source_type', '') = stream.source_type
			AND member.generation_id = `

	completeCaptureVerdict = `
		HAVING count(*) > 0
			AND (stream.fact_kind <> 'aws_ssm_host_application' OR (
				count(DISTINCT COALESCE(member.payload->>'capture_time', '')) = 1
				AND min(COALESCE(member.payload->>'capture_time', '')) <> ''
			))`
)
