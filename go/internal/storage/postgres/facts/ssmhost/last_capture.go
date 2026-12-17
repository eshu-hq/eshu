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
// holds a complete capture, else the most recently activated superseded or
// completed generation that does. Activation order, not ingestion order, makes
// a silent host keep the answer it was last served: a generation replayed
// after a newer-ingested one was served later. Failed and never-activated
// generations never serve, and a scope with no active generation serves
// nothing.
//
// Completeness mirrors the stream verdicts in go/internal/facts/cloud
// (AssessSSMHostApplicationStream, AssessSSMHostPlatformStream), so a capture
// the consumer would drop never evicts one it accepts. Application and
// inventory platform captures need one RFC 3339 capture_time across their live
// rows. A DescribeInstanceInformation platform capture needs, on every live
// row, no capture_time and an RFC 3339 observation_time; the consumer reads
// only its first row, so requiring all of them keeps the choice independent of
// row order. Conflicting platform content stays the consumer's verdict.
//
// A row with a missing or blank instance_id names no host and has no capture
// history. It is served from the active generation only, so the consumer still
// quarantines it.
//
// Completeness is read from fact_records directly, never from the candidate
// rows: a name, package, or cursor predicate narrows which rows return, not
// which capture is current, so an application removed by a newer capture is
// never resurrected from an older one.
//
// Cost: the candidate CTE materializes every live row matching the caller's
// predicates across all retained generations, once per page, so it grows with
// retention depth. Resolution adds one completeness probe per candidate stream
// when the host reported in the active generation, plus one per older
// generation walked while it stayed silent. Each probe is keyed by kind,
// instance, scope, and generation, the leading columns of
// fact_records_aws_ssm_host_instance_lookup_idx. The inner OFFSET 0 orders the
// generations before the probe filters them, so the walk can stop at the first
// match; the outer ORDER BY keeps the pick correct under any plan.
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
	COALESCE(candidate.payload->>'instance_id', '') AS instance_id,
	COALESCE(candidate.payload->>'source_type', '') AS source_type
FROM candidate
),
latest AS MATERIALIZED (
SELECT
	stream.*,
	CASE
	WHEN stream.instance_id !~ '[^[:space:]]' THEN active.generation_id
	WHEN EXISTS (` + completeCaptureProbe + `active.generation_id` + completeCaptureVerdict + `)
	THEN active.generation_id
	ELSE (
		SELECT prior.generation_id
		FROM (
			SELECT generation.generation_id, generation.activated_at, generation.ingested_at
			FROM scope_generations AS generation
			WHERE generation.scope_id = stream.scope_id
				AND generation.generation_id <> active.generation_id
				AND generation.status IN ('superseded', 'completed')
				AND generation.activated_at IS NOT NULL
			ORDER BY generation.activated_at DESC, generation.ingested_at DESC, generation.generation_id DESC
			OFFSET 0
		) AS prior
		WHERE EXISTS (` + completeCaptureProbe + `prior.generation_id` + completeCaptureVerdict + `)
		ORDER BY prior.activated_at DESC, prior.ingested_at DESC, prior.generation_id DESC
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
	AND latest.instance_id = COALESCE(candidate.payload->>'instance_id', '')
	AND latest.partition = COALESCE(candidate.payload->>'partition', '')
	AND latest.account_id = COALESCE(candidate.payload->>'account_id', '')
	AND latest.region = COALESCE(candidate.payload->>'region', '')
	AND latest.source_type = COALESCE(candidate.payload->>'source_type', '')`
)

// captureTimePattern accepts what time.Parse(time.RFC3339, s) accepts (signed
// years aside), calendar days and leap years included, in syntax Postgres
// regular expressions and Go's regexp read alike.
const captureTimePattern = `^(?:[0-9]{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12][0-9]|3[01])` +
	`|(?:0[469]|11)-(?:0[1-9]|[12][0-9]|30)` +
	`|02-(?:0[1-9]|1[0-9]|2[0-8]))` +
	`|(?:[0-9]{2}(?:0[48]|[2468][048]|[13579][26])|(?:[02468][048]|[13579][26])00)-02-29)` +
	`T(?:[01]?[0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:[.,][0-9]+)?` +
	`(?:Z|[+-](?:[01][0-9]|2[0-4]):(?:[0-5][0-9]|60))$`

// completeCaptureProbe and completeCaptureVerdict bracket the generation id of
// one stream's completeness probe. The literal kind list repeats the partial
// index predicate, which a join-bound fact_kind alone cannot prove.
const (
	completeCaptureProbe = `
		SELECT 1
		FROM fact_records AS member
		WHERE member.domain_family = 'cloud_infra'
			AND member.fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')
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
			AND CASE
				WHEN stream.fact_kind = 'aws_ssm_host_platform'
					AND stream.source_type = 'describe_instance_information'
				THEN bool_and(COALESCE(member.payload->>'capture_time', '') = ''
					AND COALESCE(member.payload->>'observation_time', '') ~ '` + captureTimePattern + `')
				ELSE count(DISTINCT COALESCE(member.payload->>'capture_time', '')) = 1
					AND min(COALESCE(member.payload->>'capture_time', '')) ~ '` + captureTimePattern + `'
			END`
)
