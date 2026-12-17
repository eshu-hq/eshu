// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/evidence"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	pgaccess "github.com/eshu-hq/eshu/go/internal/runtime/postgres"
	"github.com/eshu-hq/eshu/go/internal/status"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
	"go.opentelemetry.io/otel/trace/noop"
)

// hostedGovernanceEnv is the environment a hosted core-api deployment sets
// for GovernanceStatusConfigFromEnv. Every value is in the vocabulary
// normalizeGovernanceConfig (status_governance.go) keeps, so the governance
// route builds its payload from an enforcing hosted policy rather than the
// defaults an unrecognized value falls back to.
var hostedGovernanceEnv = map[string]string{
	"ESHU_GOVERNANCE_MODE":                 "hosted_single_tenant",
	"ESHU_GOVERNANCE_STATE":                "enforcing",
	"ESHU_GOVERNANCE_SOURCE_KIND":          "environment",
	"ESHU_GOVERNANCE_POLICY_REVISION_HASH": "sha256:0123456789abcdef",
	"ESHU_GOVERNANCE_AUDIT_STATE":          "configured",
}

// statusWiring selects the configuration a StatusHandler probe sets beyond
// wiredStatusHandler: each field is a value production sets from the
// environment or the binary, not a store.
type statusWiring struct {
	// governance sets Governance from hostedGovernanceEnv, as cmd/core-api
	// does through GovernanceStatusConfigFromEnv.
	governance bool
	// posture sets NarrationPosture, which BuildCoreRouter assigns when the
	// binary supplies one.
	posture bool
	// summary turns the stored status summary on
	// (ESHU_STATUS_SUMMARY_READ_ENABLED=true, which active-work-source.md
	// tells operators to set for the API and MCP server).
	summary bool
}

// wiredStatusHandlerState builds the StatusHandler in one of its two
// production wiring states. The first is wiredStatusHandler: Governance and
// NarrationPosture unset and the stored summary off, as BuildCoreRouter
// leaves them under an empty environment. The second sets all three, as a
// hosted cmd/core-api does. With NarrationPosture set the answer narration
// route answers from that function instead of the status snapshot. One
// builder sets every value, so the tool replay (replayBuilders) and every
// probe of the handler share one wiring per state.
func wiredStatusHandlerState(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) *query.StatusHandler {
	return wiredStatusHandlerWith(sql, graph, statusWiring{governance: second, posture: second, summary: second})
}

// wiredStatusHandlerWith builds the StatusHandler with the configuration w
// selects. A probe uses it directly only for a state the two wiring states do
// not cover: the answer narration route with the stored summary on and no
// posture function, the one state in which that route reads the summary.
func wiredStatusHandlerWith(sql *audit.Recorder, graph *audit.GraphRecorder, w statusWiring) *query.StatusHandler {
	h := wiredStatusHandler(sql, graph)
	if w.governance {
		h.Governance = query.GovernanceStatusConfigFromEnv(func(key string) string { return hostedGovernanceEnv[key] }, true)
	}
	if w.posture {
		// A stand-in for the binary's posture function: production's
		// BuildNarrationPosture (askwiring.go) reads runtime gate state, and
		// this returns the default posture. Either way the route reads no
		// store once a posture function is set.
		h.NarrationPosture = status.DefaultAnswerNarrationStatus
	}
	if w.summary {
		h.StatusReader = wiredSummaryStatusReader(sql)
	}
	return h
}

// wiredEvidenceHandlerState is wiredEvidenceHandler with the stored status
// summary on in its second wiring state, since the live evidence bundle reads
// the same status reader as the StatusHandler.
func wiredEvidenceHandlerState(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) *evidence.Handler {
	h := wiredEvidenceHandler(sql, graph)
	if second {
		h.StatusReader = wiredSummaryStatusReader(sql)
	}
	return h
}

// summaryClockStatement identifies the stored summary's clock read
// (summary.Select's clockSQL, unexported): the one statement that decides
// whether the reader goes on to read status_summary_snapshots.
const summaryClockStatement = "to_regclass(format('%I.%I', current_schema(), 'status_summary_snapshots'))"

// wiredSummaryStatusReader builds the status reader as newCoreStatusReader
// (serve_adapters_core.go) does with ESHU_STATUS_SUMMARY_READ_ENABLED=true:
// wiredStatusReader with the summary reader on. The reader reads through the
// probe's db.ReadStore Recorder, the production port type, so no seam is
// needed: a Recorder.Rows hook answers the clock read with the database clock
// and an installed table, and summary.Select then reads the stored row. That
// row comes back missing (the Recorder answers it empty), so each model falls
// back to its live statements and the probe records both the summary read and
// the live tables. The hook answers only the clock statement and passes every
// other statement to any hook already set. recordingDB, which panics on a
// row, never sends that statement: the summary reader is not on the *sql.DB
// ports.
func wiredSummaryStatusReader(sql *audit.Recorder) status.Reader {
	reader, err := pgstatus.NewStatusSummaryReader(func(key string) string {
		if key == summary.ReadEnabledEnv {
			return "true"
		}
		return ""
	})
	if err != nil {
		panic(err)
	}
	prior := sql.Rows
	sql.Rows = func(statement string) db.Rows {
		if strings.Contains(statement, summaryClockStatement) {
			return audit.StaticRows([]any{time.Now().UTC(), true})
		}
		if prior != nil {
			return prior(statement)
		}
		return nil
	}
	return pgaccess.NewSnapshotStatusReader(sql, func(queryer db.Queryer) status.Reader {
		return pgstatus.NewStatusStore(queryer).WithSummaryReader(reader)
	}, noop.NewTracerProvider().Tracer("audit"))
}

// The StatusHandler port reasons probedHandlerPorts cites. Governance is
// configuration: the first wiring state leaves it zero, as BuildCoreRouter
// does when the binary passes none, and wiredStatusHandlerState sets it in the
// second. NarrationPosture is a function BuildCoreRouter assigns through
// router.Status after the StatusHandler literal; productionPorts sees that
// assignment through routerFieldLiteral, so the port table lists it as omitted.
// The probes drive it nil and set.
const (
	statusGovernanceNotAStore = "configuration, not a store: zero in the first wiring state, set from " +
		"GovernanceStatusConfigFromEnv in the second (wiredStatusHandlerState)"
	statusNarrationPostureUnset = "a function, not a store, assigned on router.Status after the literal " +
		"(BuildCoreRouter); driven nil and set by wiredStatusHandlerState"
)
