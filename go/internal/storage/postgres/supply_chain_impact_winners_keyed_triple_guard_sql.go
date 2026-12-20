// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The plain-column lenient keyed probe (#11691; the triple-guarded probe
// of #9975 round 6 with its key-presence guard conjuncts dropped): the
// plain-column twin of the shipped payload-expression narrow probe in
// supply_chain_impact_winners_keyed_sql.go. The whole-chunk twin below serves
// the chunked-full path; the marker-gated per-tick budgeted probe is the
// TOP-1 text (#11120 lane A, see winnersKeyedProbeVariant). The audit keeps
// the legacy statement as its oracle.

// winnersKeyedNarrowProbeSelectKeyPresence renders the plain-column twin of
// the shipped payload-expression narrow probe in
// supply_chain_impact_winners_keyed_sql.go. The whole-chunk twin here serves
// the chunked-full path; the marker-gated per-tick budgeted probe is the
// TOP-1 text (#11120 lane A, see winnersKeyedProbeVariant). The audit keeps
// the legacy statement as its oracle.
//
// The triple legs are plain equalities with no key-presence guards
// (Refs #11691): the supports writer stores a missing key and a JSON null as
// ”, so the plain equality already reads both as the coalesced identifier,
// exactly like the shipped probe's lenient OR arms. The guard conjuncts the
// round-6 probe carried are dropped; the c0 and advisory legs are plain
// COALESCE equalities with no guards, as before. The MATERIALIZED marker and
// OFFSET 0 guard are load-bearing for the same reason as the shipped probe's.
// The key-presence fill still backfills the bits for older rows under its own
// marker (the column, the fill, and the covering index are unchanged).
func winnersKeyedNarrowProbeSelectKeyPresence(identsTable string) string {
	return `WITH narrow AS MATERIALIZED (
    SELECT fact.fact_id, fact.scope_id, fact.generation_id
    FROM ` + identsTable + ` AS ident
    CROSS JOIN LATERAL (
        SELECT s.fact_id, s.scope_id, s.generation_id
        FROM supply_chain_impact_finding_supports AS s
        WHERE s.package_id = ident.package_id
          AND s.repository_id = ident.repository_id
          AND s.subject_digest = ident.subject_digest
          AND COALESCE(NULLIF(s.cve_id, ''), NULLIF(s.advisory_id, ''), '') = ident.c0
          AND s.advisory_id = ident.advisory_id
        OFFSET 0
    ) AS fact
)
SELECT ` + winnersKeyedNarrowColumns + ` FROM narrow
`
}

// buildWinnersKeyedNarrowKeyPresenceSQL persists the plain-column lenient
// probe over the whole identifier set: one row per pre-filter copy. It is the
// whole-chunk twin of the budgeted per-identifier insert below (same body,
// staged source table there), so the two cannot silently split; the winners
// contract pins this text. The shipped payload-expression build stays the
// audit oracle and the pre-marker fallback.
var buildWinnersKeyedNarrowKeyPresenceSQL = `
CREATE TEMP TABLE winners_keyed_narrow ON COMMIT DROP AS
` + winnersKeyedNarrowProbeSelectKeyPresence(winnersKeyedIdentsTable)

// insertWinnersKeyedNarrowKeyPresenceBatchSQL probes exactly the staged
// identifier with the plain-column lenient probe and appends its copies to
// the narrow table. Same RowsAffected budget contract as the shipped batch
// insert above; the two share nothing but the output columns, so the flip
// between them is explicit (see winnersKeyedProbeVariant), never a silent
// derivation.
var insertWinnersKeyedNarrowKeyPresenceBatchSQL = `INSERT INTO ` + winnersKeyedNarrowTable + `
` + winnersKeyedNarrowProbeSelectKeyPresence(winnersKeyedBatchIdentsTable)

// selectWinnersKeyPresenceFillReadySQL reports whether the key-presence fill
// completed its disagreement-0 verification for the marker ($1). No row, or
// a NULL completed_at, reads as not ready: the tick then runs the shipped
// payload-expression probe, which is correct on unfilled rows, instead of
// the plain-column lenient one.
const selectWinnersKeyPresenceFillReadySQL = `
SELECT completed_at IS NOT NULL FROM supply_chain_impact_finding_supports_backfill WHERE marker_name = $1`

// winnersKeyedProbeVariant selects the budgeted narrow probe's per-identifier
// insert for one tick: the TOP-1 text over the covering winner index once the
// key-presence and known-exploited fill markers are complete (#12366), the shipped text
// before that. TOP-1 composes the shipped lenient triple legs verbatim
// (Refs #11691: plain equalities, no key-presence guards — both probes read
// a missing key and a JSON null as ”) and only extends the select list with
// the plain ranking columns the winner step orders by. The default (no
// marker row) stays on the shipped text, which is lenient on every leg, so
// an unfilled row matches exactly as before.
func winnersKeyedProbeVariant(top1Ready bool) string {
	if top1Ready {
		return insertWinnersKeyedTop1NarrowBatchSQL
	}
	return insertWinnersKeyedNarrowBatchSQL
}

// winnersKeyPresenceFillCompleted reports whether the key-presence fill's
// marker completed its disagreement-0 verification. Any read failure,
// including a missing marker row, reads as not ready: the tick then runs the
// shipped probe, so an unreadable gate can never flip the tick onto the
// plain-column text.
func winnersKeyPresenceFillCompleted(ctx context.Context, q db.Queryer) bool {
	return winnersFillMarkerCompleted(ctx, q, SupplyChainImpactKeyPresenceFillMarker)
}

// winnersKnownExploitedFillCompleted reports whether the known-exploited
// fill's marker completed its disagreement-0 verification (#12366). The
// TOP-1 probe reads the typed column only when this and the key-presence
// marker are both complete, so it never ranks on a fail-closed FALSE.
func winnersKnownExploitedFillCompleted(ctx context.Context, q db.Queryer) bool {
	return winnersFillMarkerCompleted(ctx, q, SupplyChainImpactKnownExploitedFillMarker)
}

// winnersFillMarkerCompleted reports whether the named fill marker completed
// its disagreement-0 verification.
func winnersFillMarkerCompleted(ctx context.Context, q db.Queryer, marker string) bool {
	rows, err := q.QueryContext(ctx, selectWinnersKeyPresenceFillReadySQL,
		marker)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false
	}
	var ready bool
	if err := rows.Scan(&ready); err != nil {
		return false
	}
	return ready && rows.Err() == nil
}
