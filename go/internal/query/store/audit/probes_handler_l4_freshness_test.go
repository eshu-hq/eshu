// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// cannedRead answers every statement that contains marker with rows.
type cannedRead struct {
	marker string
	rows   [][]any
}

// canned returns a Recorder.Rows hook that answers a statement with the rows
// of the first read whose marker it contains, and every other statement with
// no rows. A changed-since read is a chain (scope, prior generation, diff),
// and each step runs only when the one before it found a row, so a probe
// answers the steps it wants walked.
func canned(reads ...cannedRead) func(string) db.Rows {
	return func(statement string) db.Rows {
		for _, read := range reads {
			if strings.Contains(statement, read.marker) {
				return audit.StaticRows(read.rows...)
			}
		}
		return nil
	}
}

func row(values ...any) [][]any { return [][]any{values} }

// The markers name one changed-since statement each
// (storage/postgres/changed_since_sql.go, service_changed_since_sql.go and
// storage/postgres/freshness/links/read_sql.go).
const (
	scopeMarker       = "AS has_pending\nFROM ingestion_scopes AS scope"
	priorMarker       = "generation.is_delta"
	retentionMarker   = "FROM generation_retention_events"
	cursorMarker      = "FROM changed_since_scope_cursor"
	chainMarker       = "WITH RECURSIVE chain AS"
	deltasMarker      = "FROM changed_since_link_deltas\nWHERE scope_id = $1"
	lineageMarker     = "WITH lineage AS"
	servicePrior      = "SELECT generation_id, observed_at\nFROM service_materialization_generations"
	serviceCounts     = "WITH prior_keys AS (\n    SELECT evidence_family"
	probeCurrentGenID = "gen:current"
	probePriorGenID   = "gen:prior"
)

var probeObservedAt = sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true}

// The scope row of resolveChangedSinceScopeQuery: a repository scope whose
// current active generation is a full (not delta) snapshot.
var (
	activeScope    = cannedRead{scopeMarker, row("scope:a", "repository", "repository:r", probeCurrentGenID, probeObservedAt, false, false)}
	unbuiltScope   = cannedRead{scopeMarker, row("scope:a", "repository", "repository:r", "", sql.NullTime{}, false, true)}
	fullPrior      = cannedRead{priorMarker, row(probePriorGenID, probeObservedAt, false)}
	expiredPrior   = cannedRead{retentionMarker, row(true, probeObservedAt)}
	linkedCursor   = cannedRead{cursorMarker, row(probeCurrentGenID, int64(2), int64(linksfreshnessstore.DigestVersion))}
	oneLinkChain   = cannedRead{chainMarker, row(probeCurrentGenID, probePriorGenID, "full", int64(linksfreshnessstore.DigestVersion), int64(1), int64(1), int64(1), int64(1))}
	oneRemovedFact = cannedRead{deltasMarker, row("facts", "retired", "key:a",
		sql.NullString{String: "file", Valid: true}, sql.NullString{}, []byte(`{"a":1}`), []byte(nil), true)}
)

// freshnessHandlerProbes drives the service changed-since route through each
// step of its read chain: an unknown service, a since generation that matches
// nothing in the served lineage, and a diff whose counts send the sample read.
func freshnessHandlerProbes() []handlerProbe {
	service := func(variant string, reads ...cannedRead) handlerProbe {
		return handlerProbe{"freshness.service_changed_since", variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			sql.Rows = canned(reads...)
			return serve(ctx, wiredFreshnessHandler(sql, false), "/api/v0/freshness/services/changed-since?service_id=svc&since_generation_id="+probePriorGenID, "")
		}}
	}
	activeLineage := cannedRead{lineageMarker, row("scope:a", false, probeCurrentGenID, probeObservedAt, false)}
	return []handlerProbe{
		service("unknown service"),
		service("since generation not found", activeLineage),
		service("diff", activeLineage,
			cannedRead{servicePrior, row(probePriorGenID, probeObservedAt)},
			cannedRead{serviceCounts, row("ownership", "added", int64(1))}),
	}
}

// changedSinceHandlerProbes drives the repository changed-since route through
// each step of its read chain: an unknown scope, a scope with no active
// generation, a since reference that matches nothing (with and without
// retention expiry), the legacy fact_records diff, and, with the link-ledger
// read switch on, a ledger miss and a one-link chain that walks the cursor,
// chain, delta, tombstone and unchanged-sample reads.
//
// The legacy diff's duplicate-row CTEs restrict alias fact with the bare
// fact_kind NOT LIKE exclusion, which the kind canary accepts through its
// kindBareColumnPins entry (TestChangedSinceCanaryPinIsExercisedAndGoesStale).
func changedSinceHandlerProbes() []handlerProbe {
	changed := func(variant, query string, ledger bool, reads ...cannedRead) handlerProbe {
		return handlerProbe{"freshness.changed_since", variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			sql.Rows = canned(reads...)
			return serve(ctx, wiredFreshnessHandler(sql, ledger), "/api/v0/freshness/changed-since?"+query, "")
		}}
	}
	const byScope = "scope_id=scope:a&since_generation_id=" + probePriorGenID
	const byRepository = "repository=repository:r&since_observed_at=2026-01-01T00:00:00Z"
	return []handlerProbe{
		changed("unknown scope", byScope, false),
		changed("scope with no active generation", byScope, false, unbuiltScope),
		changed("since generation not found", byScope, false, activeScope),
		changed("since generation retention expired", byScope, false, activeScope, expiredPrior),
		changed("legacy diff by scope", byScope, false, activeScope, fullPrior),
		changed("legacy diff by repository and observed-at", byRepository, false, activeScope, fullPrior),
		changed("ledger on, no cursor", byScope, true, activeScope, fullPrior),
		changed("ledger on, cursor with no chain", byScope, true, activeScope, fullPrior, linkedCursor),
		changed("ledger on, one-link chain", byScope, true, activeScope, fullPrior, linkedCursor, oneLinkChain, oneRemovedFact),
	}
}
