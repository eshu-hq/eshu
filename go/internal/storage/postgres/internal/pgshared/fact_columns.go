// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import "strings"

// ColumnsPerFactRow is the number of columns in the fact_records INSERT:
// the 17 content columns plus domain_family (#11944) appended last. The
// conflict clause deliberately leaves domain_family out of DO UPDATE SET
// (it is a pure function of fact_kind), so a cross-family kind change on
// an existing row fails closed on the 506 CHECK instead of moving leaves.
const ColumnsPerFactRow = 18

// FactEnvelopeSelectColumns is the canonical column list for fact_records
// envelope scans shared by root filtered readers and leaf domain folders.
const FactEnvelopeSelectColumns = `
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    schema_version,
    collector_kind,
    fencing_token,
    source_confidence,
    source_system,
    source_fact_key,
    COALESCE(source_uri, ''),
    COALESCE(source_record_id, ''),
    observed_at,
    is_tombstone,
    payload`

// ProtectedStaticScopeFactPredicate excludes derived scopes and advisory fact
// kinds that protected supply-chain impact snapshots obtain from published
// receipts instead of direct fact_records scans.
const ProtectedStaticScopeFactPredicate = `scope_id NOT LIKE 'image://derived/%'
  AND fact_kind NOT IN ('vulnerability.cve', 'vulnerability.affected_package',
                        'vulnerability.affected_product', 'vulnerability.epss_score',
                        'vulnerability.known_exploited')`

// ListFactsByKindAndPayloadValueQuery loads the first bounded page of one fact
// kind filtered by a top-level JSON payload key allowlist. The first page and
// cursor page are kept as separate statements so prepared generic plans keep
// using the keyset index predicate (#6154).
const ListFactsByKindAndPayloadValueQuery = `
SELECT` + FactEnvelopeSelectColumns + `
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = $3
  AND payload ->> $4 = ANY($5::text[])
  AND domain_family IN (` + AllDomainFamiliesPredicateLiteral + `)
ORDER BY observed_at ASC, fact_id ASC
LIMIT $6
`

// ListFactsByKindAndPayloadValueCursorQuery loads subsequent bounded pages of
// one fact kind filtered by a top-level JSON payload key allowlist.
const ListFactsByKindAndPayloadValueCursorQuery = `
SELECT` + FactEnvelopeSelectColumns + `
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = $3
  AND payload ->> $4 = ANY($5::text[])
  AND (observed_at, fact_id) > ($6::timestamptz, $7::text)
  AND domain_family IN (` + AllDomainFamiliesPredicateLiteral + `)
ORDER BY observed_at ASC, fact_id ASC
LIMIT $8
`

var (
	// ProtectedStaticFactsByPayloadQuery is ListFactsByKindAndPayloadValueQuery
	// narrowed by ProtectedStaticScopeFactPredicate for protected impact snapshots.
	ProtectedStaticFactsByPayloadQuery = strings.Replace(ListFactsByKindAndPayloadValueQuery,
		"WHERE scope_id =", "WHERE "+ProtectedStaticScopeFactPredicate+"\n  AND scope_id =", 1)
	// ProtectedStaticFactsByPayloadCursorQuery is
	// ListFactsByKindAndPayloadValueCursorQuery narrowed by
	// ProtectedStaticScopeFactPredicate for protected impact snapshots.
	ProtectedStaticFactsByPayloadCursorQuery = strings.Replace(ListFactsByKindAndPayloadValueCursorQuery,
		"WHERE scope_id =", "WHERE "+ProtectedStaticScopeFactPredicate+"\n  AND scope_id =", 1)
)
