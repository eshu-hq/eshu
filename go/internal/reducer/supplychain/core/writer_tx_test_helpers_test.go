// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	sctestutil "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// fakeImpactBeginner adapts a testutil.FakeExecer into the writer's
// transaction surface. The rows the writer hands to the supports maintainer land
// on inserts in the batched versioned shape (deduplicated and chunked as the real
// maintainer binds them), so the row-decoding and chunk-count assertions keep
// reading what the writer built; every other statement (the conflict-domain lock
// and the retraction) lands on control. Every statement, and the supports upsert
// as fakeSupportsUpsertQuery, is also appended to all, in order.
type fakeImpactBeginner struct {
	inserts *testutil.FakeExecer
	state   *fakeImpactTxState
}

type fakeImpactTxState struct {
	control   testutil.FakeExecer
	all       []testutil.ExecCall
	commits   int
	rollbacks int
	// failOn fails the first statement whose query equals it.
	failOn string
	// rowsAffected overrides the RowsAffected the fake reports for a query, so a
	// test can make the fencing admission report a rejection (0 rows).
	rowsAffected map[string]int64
	// retractCounts feeds the replace-set retraction's CTE-based counts:
	// tombstoned rows and marked dirty-log keys, per retract query. A query
	// absent from the map reports one and one, matching the control
	// FakeExecer's RowsAffected default the Exec-based runner used to see.
	retractCounts map[string][2]int64
	// stored feeds the changed-row read inside the write transaction; cveRows
	// feeds the recovery CVE read, with cveMembers carrying each recovery
	// row's advisory group member set (#10408). A nil queryErr means the
	// reads succeed.
	stored     []fakeStoredFinding
	cveRows    []string
	cveMembers map[string][]string
	queryErr   error
	// candidates feeds the suppression/affected_product diff baseline read;
	// diffPairs feeds one pair read, keyed by (prior, current) generation id;
	// wholeGen feeds the no-baseline whole-generation read (#10019).
	candidates               []writer.SuppressionGeneration
	diffPairs                map[[2]string][]writer.SuppressionDiffRow
	wholeGen                 []writer.SuppressionDiffRow
	affectedProductDiffPairs map[[2]string][][2]string
	affectedProductWholeGen  [][2]string
	// passStateFenced feeds the scope pass-state fence decision read and
	// passStateRecorded its write-outcome column (#10422). Zero values
	// report fence open, preserving every existing test's behavior.
	passStateFenced   bool
	passStateRecorded int64
	// goEvidenceCurrent is how many of the loaded go-evidence pairs the recheck
	// finds current (#11327). Zero reports none current.
	goEvidenceCurrent int
	// goEvidenceIsolation is the transaction_isolation the recheck reports; empty
	// reports read committed.
	goEvidenceIsolation string
}

// fakeStoredFinding is one ACTIVE fact_records row the changed-row read returns;
// the production query excludes tombstoned rows.
type fakeStoredFinding struct {
	factID         string
	generationID   string
	stableKey      string
	digest         string
	identityDigest string
	cveID          string
	advisoryID     string
	fencingToken   int64
	// suppressionState is the row's stored suppression_state; empty reads as
	// the production select's default, active.
	suppressionState string
	// members is the advisory-group member set the row's provenance carries
	// (#10408). The fake renders it as the JSON text the production select
	// projects, so the read path parses exactly what Postgres returns.
	members []string
	// evidenceFactIDs is the evidence fact id set the row's payload carries
	// (#10880 ruling decision 4), rendered the same way as members.
	evidenceFactIDs []string
	// packageID, repositoryID and subjectDigest render the stored row's
	// canonical winners-key components the way the production select
	// projects them (#11411).
	packageID, repositoryID, subjectDigest string
	// keyFallback renders the select's last column: true when the support's own
	// stable_fact_key was NULL, so the read ran the fact_records fallback probe
	// for this row (#11415).
	keyFallback bool
}

// fakeImpactSuppressionState renders a stored suppression state the way the
// production select projects it: active when the payload carries none.
func fakeImpactSuppressionState(state string) string {
	if state == "" {
		return "active"
	}
	return state
}

// fakeImpactMembersJSON renders a member set the way the production selects
// project it: a JSON array, '[]' when the finding carries none.
func fakeImpactMembersJSON(members []string) string {
	if len(members) == 0 {
		return "[]"
	}
	encoded, _ := json.Marshal(members)
	return string(encoded)
}

// fakeImpactRows is a SupplyChainImpactRows over fixed rows of scan values.
type fakeImpactRows struct {
	rows [][]any
	at   int
}

func (r *fakeImpactRows) Next() bool   { r.at++; return r.at <= len(r.rows) }
func (r *fakeImpactRows) Err() error   { return nil }
func (r *fakeImpactRows) Close() error { return nil }
func (r *fakeImpactRows) Scan(dest ...any) error {
	if len(dest) != len(r.rows[r.at-1]) {
		return fmt.Errorf("fakeImpactRows: scan %d destinations for %d values", len(dest), len(r.rows[r.at-1]))
	}
	for i, value := range r.rows[r.at-1] {
		switch d := dest[i].(type) {
		case *string:
			*d = value.(string)
		case *bool:
			*d = value.(bool)
		case *int64:
			*d = value.(int64)
		case *time.Time:
			*d = value.(time.Time)
		}
	}
	return nil
}

// fakeImpactResult is a sql.Result reporting a fixed affected-row count.
type fakeImpactResult int64

func (fakeImpactResult) LastInsertId() (int64, error)   { return 0, nil }
func (r fakeImpactResult) RowsAffected() (int64, error) { return int64(r), nil }

func newFakeImpactBeginner(inserts *testutil.FakeExecer) fakeImpactBeginner {
	return fakeImpactBeginner{inserts: inserts, state: &fakeImpactTxState{}}
}

func (b fakeImpactBeginner) BeginSupplyChainImpactTx(context.Context) (SupplyChainImpactTx, error) {
	return fakeImpactTx(b), nil
}

type fakeImpactTx fakeImpactBeginner

var errFakeImpactStatement = errors.New("injected statement failure")

func (t fakeImpactTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.state.all = append(t.state.all, testutil.ExecCall{Query: query, Args: args})
	if t.state.failOn != "" && query == t.state.failOn {
		return nil, errFakeImpactStatement
	}
	if n, ok := t.state.rowsAffected[query]; ok {
		return fakeImpactResult(n), nil
	}
	return t.state.control.ExecContext(ctx, query, args...)
}

// fakeSupportsUpsertQuery names the supports upsert in the fake's statement log:
// the fake maintainer records the call there in place of a SQL text.
const fakeSupportsUpsertQuery = "fake: supports upsert from the writer's rows"

var _ SupplyChainImpactSupportsMaintainer = fakeImpactTx{}

// UpsertImpactSupportRows records the rows the writer hands to the supports
// maintainer: a statement-log entry, and the rows in the batched versioned shape on
// inserts.
func (t fakeImpactTx) UpsertImpactSupportRows(ctx context.Context, rows []factwrite.VersionedRow) (SupplyChainImpactSupportsWrite, error) {
	t.state.all = append(t.state.all, testutil.ExecCall{Query: fakeSupportsUpsertQuery})
	if t.state.failOn != "" && fakeSupportsUpsertQuery == t.state.failOn {
		return SupplyChainImpactSupportsWrite{}, errFakeImpactStatement
	}
	if err := factwrite.BatchInsertVersionedFacts(ctx, t.inserts, rows); err != nil {
		return SupplyChainImpactSupportsWrite{}, err
	}
	return SupplyChainImpactSupportsWrite{Inserted: int64(len(rows))}, nil
}

// RecordRetractedImpactSupports counts nothing: the fake has no instruments.
func (fakeImpactTx) RecordRetractedImpactSupports(context.Context, int64) {}

func (t fakeImpactTx) QueryContext(_ context.Context, query string, args ...any) (SupplyChainImpactRows, error) {
	t.state.all = append(t.state.all, testutil.ExecCall{Query: query, Args: args})
	if t.state.queryErr != nil {
		return nil, t.state.queryErr
	}
	if t.state.failOn != "" && query == t.state.failOn {
		return nil, errFakeImpactStatement
	}
	switch query {
	case writer.SupplyChainImpactGoEvidenceRecheckQuery:
		rows := make([][]any, 0, t.state.goEvidenceCurrent)
		for i := 0; i < t.state.goEvidenceCurrent; i++ {
			isolation := t.state.goEvidenceIsolation
			if isolation == "" {
				isolation = "read committed"
			}
			rows = append(rows, []any{fmt.Sprintf("go-scope-%d", i), isolation})
		}
		return &fakeImpactRows{rows: rows}, nil
	case writer.ListStoredSupplyChainImpactFindingsQuery:
		rows := make([][]any, 0, len(t.state.stored))
		for _, row := range t.state.stored {
			rows = append(rows, []any{row.factID, row.generationID, row.stableKey, row.digest, row.identityDigest, row.cveID, row.advisoryID, row.fencingToken, fakeImpactMembersJSON(row.members), fakeImpactSuppressionState(row.suppressionState), fakeImpactMembersJSON(row.evidenceFactIDs), row.packageID, row.repositoryID, row.subjectDigest, row.keyFallback})
		}
		return &fakeImpactRows{rows: rows}, nil
	case writer.ListSupplyChainImpactCVEIDsQuery:
		rows := make([][]any, 0, len(t.state.cveRows))
		for _, id := range t.state.cveRows {
			rows = append(rows, []any{id, fakeImpactMembersJSON(t.state.cveMembers[id])})
		}
		return &fakeImpactRows{rows: rows}, nil
	case writer.ListSupplyChainImpactGroupIDsQuery:
		rows := make([][]any, 0, len(t.state.stored)+len(t.state.cveRows))
		for _, row := range t.state.stored {
			rows = append(rows, []any{row.cveID, row.advisoryID})
		}
		for _, id := range t.state.cveRows {
			rows = append(rows, []any{id, ""})
		}
		return &fakeImpactRows{rows: rows}, nil
	case writer.SelectSuppressionCandidatesQuery:
		rows := make([][]any, 0, len(t.state.candidates))
		for _, g := range t.state.candidates {
			rows = append(rows, []any{
				g.GenerationID, g.Status, !g.ActivatedAt.IsZero(),
				g.IngestedAt, g.Admitted, g.Owed,
			})
		}
		return &fakeImpactRows{rows: rows}, nil
	case writer.SelectSuppressionDiffPairQuery:
		var key [2]string
		if len(args) == 3 {
			if prior, ok := args[2].(string); ok {
				key[0] = prior
			}
			if current, ok := args[1].(string); ok {
				key[1] = current
			}
		}
		return &fakeImpactRows{rows: suppressionDiffFakeRows(t.state.diffPairs[key])}, nil
	case writer.SelectSuppressionWholeGenerationQuery:
		return &fakeImpactRows{rows: suppressionDiffFakeRows(t.state.wholeGen)}, nil
	case writer.SelectAffectedProductDiffPairQuery:
		var key [2]string
		if len(args) == 3 {
			if prior, ok := args[2].(string); ok {
				key[0] = prior
			}
			if current, ok := args[1].(string); ok {
				key[1] = current
			}
		}
		return &fakeImpactRows{rows: affectedProductDiffFakeRows(t.state.affectedProductDiffPairs[key])}, nil
	case writer.SelectAffectedProductWholeGenerationQuery:
		return &fakeImpactRows{rows: affectedProductDiffFakeRows(t.state.affectedProductWholeGen)}, nil
	case writer.SetSuppressionDiffStatementTimeoutQuery:
		return &fakeImpactRows{}, nil
	case writer.RetractSupersededSupplyChainImpactFindingsQuery, writer.RetractSupersededSupplyChainImpactFindingsScopedQuery:
		counts, ok := t.state.retractCounts[query]
		if !ok {
			counts = [2]int64{1, 1}
		}
		// The retraction is a Query statement (it returns the CTE-based
		// tombstoned/marked counts), but like the pass-state fence it lands
		// on control too, so the statement-stream assertions keep reading
		// the whole write in order.
		t.state.control.Execs = append(t.state.control.Execs, testutil.ExecCall{Query: query, Args: args})
		return &fakeImpactRows{rows: [][]any{{counts[0], counts[1]}}}, nil
	case writer.SupplyChainImpactScopePassStateQuery:
		// The pass-state upsert is a control statement (not a batched fact
		// insert), so it lands on control like the lock, admission, and
		// retraction, keeping the statement-stream assertions whole.
		t.state.control.Execs = append(t.state.control.Execs, testutil.ExecCall{Query: query, Args: args})
		return &fakeImpactRows{rows: [][]any{{t.state.passStateFenced, t.state.passStateRecorded}}}, nil
	}
	return nil, errors.New("unexpected query " + query)
}

func (t fakeImpactTx) Commit() error   { t.state.commits++; return nil }
func (t fakeImpactTx) Rollback() error { t.state.rollbacks++; return nil }

// suppressionDiffFakeRows renders diff rows as the pair and whole-generation
// reads return them: suppression id, current CVE id, prior CVE id, current
// advisory id, prior advisory id.
func suppressionDiffFakeRows(rows []writer.SuppressionDiffRow) [][]any {
	out := make([][]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, []any{row.SuppressionID, row.CurrentCVEID, row.PriorCVEID, row.CurrentAdvisoryID, row.PriorAdvisoryID})
	}
	return out
}

func affectedProductDiffFakeRows(rows [][2]string) [][]any {
	out := make([][]any, 0, len(rows))
	for _, pair := range rows {
		out = append(out, []any{pair[0], pair[1]})
	}
	return out
}

type failureClassifier interface {
	FailureClass() string
	Retryable() bool
}

func retractTestWrite() SupplyChainImpactWrite {
	return SupplyChainImpactWrite{
		FencingToken: 1,
		IntentID:     "intent-retract",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-retract",
		SourceSystem: "vulnerability_intelligence",
		Cause:        "vulnerability evidence observed",
		Findings: []SupplyChainImpactFinding{{
			CVEID:           "CVE-2026-0001",
			PackageID:       sctestutil.PackageID,
			PURL:            sctestutil.ImpactPURL,
			ObservedVersion: "1.2.3",
			RequestedRange:  "^1.2.0",
			MatchReason:     "npm_semver_affected_range",
			Status:          SupplyChainImpactAffectedExact,
			Confidence:      "exact",
			RepositoryID:    sctestutil.RepositoryID,
			CanonicalWrites: 1,
			EvidenceFactIDs: []string{"cve-1", "affected-1"},
		}},
	}
}

func changedTestFinding(cveID string) SupplyChainImpactFinding {
	return SupplyChainImpactFinding{
		CVEID:           cveID,
		PackageID:       sctestutil.PackageID,
		PURL:            sctestutil.ImpactPURL,
		ObservedVersion: "1.2.3",
		RequestedRange:  "^1.2.0",
		MatchReason:     "npm_semver_affected_range",
		Status:          SupplyChainImpactAffectedExact,
		Confidence:      "exact",
		CVSSScore:       7.5,
		RepositoryID:    sctestutil.RepositoryID,
		CanonicalWrites: 1,
		EvidenceFactIDs: []string{"cve-1", "affected-1"},
	}
}

func changedTestWrite(findings ...SupplyChainImpactFinding) SupplyChainImpactWrite {
	return SupplyChainImpactWrite{
		FencingToken: 10,
		IntentID:     "intent-changed",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-changed",
		SourceSystem: "vulnerability_intelligence",
		Cause:        "vulnerability evidence observed",
		Findings:     findings,
	}
}

func changedTestWriter() (PostgresSupplyChainImpactWriter, fakeImpactBeginner) {
	beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
	return PostgresSupplyChainImpactWriter{DB: beginner, Now: func() time.Time { return time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC) }}, beginner
}

func storedLike(write SupplyChainImpactWrite, finding SupplyChainImpactFinding) fakeStoredFinding {
	return fakeStoredFinding{
		factID:          writer.SupplyChainImpactFactID(write, finding),
		generationID:    write.GenerationID,
		stableKey:       writer.SupplyChainImpactStableFactKey(write, finding),
		digest:          writer.SupplyChainImpactContentDigest(write, finding),
		cveID:           finding.CVEID,
		fencingToken:    5,
		evidenceFactIDs: finding.EvidenceFactIDs,
		packageID:       finding.PackageID,
		repositoryID:    finding.RepositoryID,
		subjectDigest:   finding.SubjectDigest,
	}
}

func priorLike(write SupplyChainImpactWrite, finding SupplyChainImpactFinding) fakeStoredFinding {
	prior := write
	prior.GenerationID = "generation-prior"
	return storedLike(prior, finding)
}

func statementPoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]map[string]uint64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	got := map[string]map[string]uint64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds" {
				continue
			}
			for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				if point.Attributes.Len() != 2 {
					t.Fatalf("statement point has %d attributes, want exactly statement and outcome", point.Attributes.Len())
				}
				statement, ok := point.Attributes.Value("statement")
				if !ok {
					t.Fatal("statement point has no statement label")
				}
				outcome, ok := point.Attributes.Value("outcome")
				if !ok {
					t.Fatal("statement point has no outcome label")
				}
				if got[statement.AsString()] == nil {
					got[statement.AsString()] = map[string]uint64{}
				}
				got[statement.AsString()][outcome.AsString()] += point.Count
			}
		}
	}
	return got
}

func statementTestInstruments(t *testing.T, reader *sdkmetric.ManualReader) *telemetry.Instruments {
	t.Helper()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	hist, err := meter.Float64Histogram("eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds")
	if err != nil {
		t.Fatalf("histogram: %v", err)
	}
	return &telemetry.Instruments{SupplyChainImpactWriteTxStatementDuration: hist}
}
