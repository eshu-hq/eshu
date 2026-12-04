// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type rrBackfillFakeResult int64

func (r rrBackfillFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r rrBackfillFakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type rrBackfillFakeRows struct {
	rows [][]any
	idx  int
}

func (r *rrBackfillFakeRows) Next() bool   { r.idx++; return r.idx <= len(r.rows) }
func (r *rrBackfillFakeRows) Err() error   { return nil }
func (r *rrBackfillFakeRows) Close() error { return nil }
func (r *rrBackfillFakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *bool:
			*d = row[i].(bool)
		case *int64:
			*d = row[i].(int64)
		case *time.Time:
			*d = row[i].(time.Time)
		case *[]byte:
			*d = row[i].([]byte)
		default:
			return fmt.Errorf("unsupported scan dest %T at col %d", dest[i], i)
		}
	}
	return nil
}

type rrBackfillFakeTx struct{ db *rrBackfillFakeDB }

func (t *rrBackfillFakeTx) QueryContext(ctx context.Context, q string, args ...any) (db.Rows, error) {
	return t.db.QueryContext(ctx, q, args...)
}

func (t *rrBackfillFakeTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return t.db.ExecContext(ctx, q, args...)
}
func (t *rrBackfillFakeTx) Commit() error   { return nil }
func (t *rrBackfillFakeTx) Rollback() error { return nil }

type rrBackfillFakeDB struct {
	ready              bool
	v0IDs              map[string]bool
	facts              map[string]facts.Envelope
	partitions         []backfill.ScopeGenerationPartition
	missingByPartition map[string][]facts.Envelope
	keyRows            []relationshipReferenceOrphanCheckRow
	onOrphanQuery      func(call int)
	pass1LoadErr       error
	hasV0Err           error
	partitionCalls     int
	pass1Calls         int
	pass2Calls         int
	pass3Calls         int
	markReadyCalls     int
	revokeReadyCalls   int
	upsertedIDs        []string
}

func newRRBackfillFakeDB() *rrBackfillFakeDB {
	return &rrBackfillFakeDB{v0IDs: map[string]bool{}, facts: map[string]facts.Envelope{}, missingByPartition: map[string][]facts.Envelope{}}
}

func (d *rrBackfillFakeDB) Begin(context.Context) (db.Transaction, error) {
	return &rrBackfillFakeTx{db: d}, nil
}

func rrEnvelopeRow(env facts.Envelope) []any {
	raw, err := json.Marshal(env.Payload)
	if err != nil {
		panic(err)
	}
	return []any{
		env.FactID, env.ScopeID, env.GenerationID, env.FactKind,
		env.StableFactKey, env.SchemaVersion, env.CollectorKind, env.FencingToken,
		env.SourceConfidence, env.SourceRef.SourceSystem, env.SourceRef.FactKey, env.SourceRef.SourceURI,
		env.SourceRef.SourceRecordID, env.ObservedAt, env.IsTombstone, raw,
	}
}

func (d *rrBackfillFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case backfill.RelationshipReferenceCandidateKeysReadySQL:
		return &rrBackfillFakeRows{rows: [][]any{{d.ready}}}, nil
	case RelationshipReferenceKeyBackfillPass1SelectV0SQL:
		d.pass1Calls++
		cursor, limit := args[0].(string), args[1].(int)
		var ids []string
		for id := range d.v0IDs {
			if id > cursor {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		if len(ids) > limit {
			ids = ids[:limit]
		}
		rows := make([][]any, len(ids))
		for i, id := range ids {
			rows[i] = []any{id}
		}
		return &rrBackfillFakeRows{rows: rows}, nil
	case hasV0RelationshipReferenceKeysSQL:
		if d.hasV0Err != nil {
			return nil, d.hasV0Err
		}
		return &rrBackfillFakeRows{rows: [][]any{{len(d.v0IDs) > 0}}}, nil
	case loadSecurityAlertFactsByIDsSQL:
		if d.pass1LoadErr != nil {
			return nil, d.pass1LoadErr
		}
		ids := []string(args[0].(array.StringArray))
		sort.Strings(ids)
		var rows [][]any
		for _, id := range ids {
			if env, ok := d.facts[id]; ok {
				rows = append(rows, rrEnvelopeRow(env))
			}
		}
		return &rrBackfillFakeRows{rows: rows}, nil
	case relationshipReferenceKeyBackfillPartitionsSQL:
		d.partitionCalls++
		rows := make([][]any, len(d.partitions))
		for i, p := range d.partitions {
			rows[i] = []any{p.ScopeID, p.GenerationID}
		}
		return &rrBackfillFakeRows{rows: rows}, nil
	case RelationshipReferenceKeyBackfillPass2FirstPageSQL, RelationshipReferenceKeyBackfillPass2CursorPageSQL:
		d.pass2Calls++
		scopeID, genID := args[0].(string), args[1].(string)
		cursorSet := query == RelationshipReferenceKeyBackfillPass2CursorPageSQL
		var cursorAt time.Time
		var cursorID string
		limit := args[2]
		if cursorSet {
			cursorAt, cursorID, limit = args[2].(time.Time), args[3].(string), args[4]
		}
		list := append([]facts.Envelope(nil), d.missingByPartition[scopeID+"|"+genID]...)
		sort.Slice(list, func(i, j int) bool {
			if !list[i].ObservedAt.Equal(list[j].ObservedAt) {
				return list[i].ObservedAt.Before(list[j].ObservedAt)
			}
			return list[i].FactID < list[j].FactID
		})
		var rows [][]any
		for _, env := range list {
			if cursorSet && (env.ObservedAt.Before(cursorAt) || (env.ObservedAt.Equal(cursorAt) && env.FactID <= cursorID)) {
				continue
			}
			rows = append(rows, rrEnvelopeRow(env))
			if len(rows) == limit.(int) {
				break
			}
		}
		return &rrBackfillFakeRows{rows: rows}, nil
	case RelationshipReferenceKeyBackfillPass3FirstPageSQL, RelationshipReferenceKeyBackfillPass3CursorPageSQL:
		d.pass3Calls++
		if d.onOrphanQuery != nil {
			d.onOrphanQuery(d.pass3Calls)
		}
		cursorSet := query == RelationshipReferenceKeyBackfillPass3CursorPageSQL
		var cScope, cGen, cFact string
		limit := args[0]
		if cursorSet {
			cScope, cGen, cFact, limit = args[0].(string), args[1].(string), args[2].(string), args[3]
		}
		list := append([]relationshipReferenceOrphanCheckRow(nil), d.keyRows...)
		sort.Slice(list, func(i, j int) bool {
			if list[i].scopeID != list[j].scopeID {
				return list[i].scopeID < list[j].scopeID
			}
			if list[i].generationID != list[j].generationID {
				return list[i].generationID < list[j].generationID
			}
			return list[i].factID < list[j].factID
		})
		var rows [][]any
		for _, item := range list {
			if cursorSet && (item.scopeID < cScope ||
				(item.scopeID == cScope && item.generationID < cGen) ||
				(item.scopeID == cScope && item.generationID == cGen && item.factID <= cFact)) {
				continue
			}
			rows = append(rows, []any{item.scopeID, item.generationID, item.factID, item.isOrphan})
			if len(rows) == limit.(int) {
				break
			}
		}
		return &rrBackfillFakeRows{rows: rows}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func (d *rrBackfillFakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	switch {
	case strings.Contains(query, "DELETE FROM relationship_reference_candidate_keys_backfill_markers"):
		d.ready = false
		d.revokeReadyCalls++
		return rrBackfillFakeResult(1), nil
	case strings.Contains(query, "INSERT INTO relationship_reference_candidate_keys_backfill_markers"):
		d.ready = true
		d.markReadyCalls++
		return rrBackfillFakeResult(1), nil
	case query == deleteV0RelationshipReferenceKeysSQL:
		var deleted int64
		for _, id := range []string(args[0].(array.StringArray)) {
			if d.v0IDs[id] {
				delete(d.v0IDs, id)
				deleted++
			}
		}
		return rrBackfillFakeResult(deleted), nil
	case strings.HasPrefix(query, guardedUpsertRelationshipReferenceCandidateKeyPrefix):
		count := len(args) / columnsPerRelationshipReferenceCandidateKeyRow
		for i := 0; i < count; i++ {
			base := i * columnsPerRelationshipReferenceCandidateKeyRow
			factID, scopeID, genID := args[base].(string), args[base+1].(string), args[base+2].(string)
			delete(d.v0IDs, factID)
			d.upsertedIDs = append(d.upsertedIDs, factID)
			key := scopeID + "|" + genID
			remaining := d.missingByPartition[key][:0]
			for _, env := range d.missingByPartition[key] {
				if env.FactID != factID {
					remaining = append(remaining, env)
				}
			}
			d.missingByPartition[key] = remaining
		}
		return rrBackfillFakeResult(count), nil
	case query == deleteRelationshipReferenceKeyOrphansSQL:
		ids := map[string]bool{}
		for _, id := range []string(args[0].(array.StringArray)) {
			ids[id] = true
		}
		var deleted int64
		kept := d.keyRows[:0]
		for _, item := range d.keyRows {
			if ids[item.factID] && item.isOrphan {
				deleted++
				continue
			}
			kept = append(kept, item)
		}
		d.keyRows = kept
		return rrBackfillFakeResult(deleted), nil
	default:
		return nil, fmt.Errorf("unexpected exec: %s", query)
	}
}

func rrFact(id, scopeID, genID, kind string, at time.Time, tombstone bool) facts.Envelope {
	return facts.Envelope{
		FactID: id, ScopeID: scopeID, GenerationID: genID, FactKind: kind,
		ObservedAt: at, IsTombstone: tombstone,
		Payload: map[string]any{"repo_id": "repo-1", "content": "kind: Application"},
	}
}

func TestRunRelationshipReferenceCandidateKeyBackfillPassHappyPathAndAlreadyReady(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	dbFake := newRRBackfillFakeDB()
	for _, id := range []string{"f-v0-live", "f-v0-tomb", "f-v0-repo", "f-v0-gone"} {
		dbFake.v0IDs[id] = true
	}
	dbFake.facts["f-v0-live"] = rrFact("f-v0-live", "s-1", "g-1", "content", at, false)
	dbFake.facts["f-v0-tomb"] = rrFact("f-v0-tomb", "s-1", "g-1", "content", at, true)
	dbFake.facts["f-v0-repo"] = rrFact("f-v0-repo", "s-1", "g-1", "repository", at, false)
	dbFake.partitions = []backfill.ScopeGenerationPartition{{ScopeID: "s-1", GenerationID: "g-1"}}
	dbFake.missingByPartition["s-1|g-1"] = []facts.Envelope{rrFact("f-p2-1", "s-1", "g-1", "file", at.Add(time.Second), false)}
	dbFake.keyRows = []relationshipReferenceOrphanCheckRow{
		{scopeID: "s-1", generationID: "g-1", factID: "f-live", isOrphan: false},
		{scopeID: "s-1", generationID: "g-1", factID: "f-orphan-1", isOrphan: true},
	}

	var state RelationshipReferenceCandidateKeyBackfillState
	rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 20, 10, time.Minute)
	if err != nil {
		t.Fatalf("happy path error: %v", err)
	}
	if !rep.Ready || !rep.Completed || !rep.MarkedReady || rep.AlreadyReady ||
		rep.Pass1Upserted != 1 || rep.Pass1Deleted != 3 || rep.Pass2Upserted != 1 ||
		rep.OrphansFound != 1 || rep.OrphansDeleted != 1 || rep.OrphansRemaining != 0 {
		t.Fatalf("unexpected happy path report: %+v", rep)
	}

	prevCalls := dbFake.pass1Calls + dbFake.pass2Calls + dbFake.pass3Calls
	rep2, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 20, 10, time.Minute)
	if err != nil || !rep2.Ready || !rep2.AlreadyReady || !rep2.Completed || rep2.MarkedReady {
		t.Fatalf("already ready call = (%+v, %v)", rep2, err)
	}
	if dbFake.pass1Calls+dbFake.pass2Calls+dbFake.pass3Calls != prevCalls {
		t.Fatal("already ready call must not execute Pass 1/2/3 queries")
	}
}

func TestRunRelationshipReferenceCandidateKeyBackfillPassBudgetYieldAndCursorResume(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	dbFake := newRRBackfillFakeDB()
	for _, id := range []string{"f-1", "f-2", "f-3"} {
		dbFake.v0IDs[id] = true
		dbFake.facts[id] = rrFact(id, "s-1", "g-1", "content", at, false)
	}
	dbFake.partitions = []backfill.ScopeGenerationPartition{{ScopeID: "s-1", GenerationID: "g-1"}}
	dbFake.missingByPartition["s-1|g-1"] = []facts.Envelope{
		rrFact("m-1", "s-1", "g-1", "content", at.Add(1*time.Second), false),
		rrFact("m-2", "s-1", "g-1", "content", at.Add(2*time.Second), false),
		rrFact("m-3", "s-1", "g-1", "content", at.Add(3*time.Second), false),
	}

	var state RelationshipReferenceCandidateKeyBackfillState
	rep1, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 1, 2, time.Minute)
	if err != nil || rep1.Ready || state.Pass1Done || state.Pass1Cursor != "f-2" {
		t.Fatalf("after yield 1: rep=%+v state=%+v err=%v", rep1, state, err)
	}
	var ready bool
	for step := 0; step < 20; step++ {
		rep, stepErr := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 1, 2, time.Minute)
		if stepErr != nil {
			t.Fatalf("step %d: %v", step, stepErr)
		}
		if rep.Ready {
			ready = true
			break
		}
	}
	if !ready || len(dbFake.upsertedIDs) != 6 {
		t.Fatalf("ready=%v upserted=%v, want true and 6 ids", ready, dbFake.upsertedIDs)
	}
}

func TestRunRelationshipReferenceCandidateKeyBackfillPass2GenerationRotationSmallerLexicographicalID(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	dbFake := newRRBackfillFakeDB()
	dbFake.partitions = []backfill.ScopeGenerationPartition{{ScopeID: "s-1", GenerationID: "gen-a"}}
	dbFake.missingByPartition["s-1|gen-a"] = []facts.Envelope{rrFact("f-a1", "s-1", "gen-a", "content", at.Add(time.Second), false)}
	// Pass 2 resuming clean verification sweep after yielding at (s-1, gen-z) when s-1 rotated to gen-a (< gen-z).
	state := RelationshipReferenceCandidateKeyBackfillState{
		Pass1Done: true, Pass2ScopeID: "s-1", Pass2GenerationID: "gen-z",
		Pass2FactObservedAt: at.Add(10 * time.Second), Pass2FactID: "f-z9", Pass2CursorSet: true,
	}
	rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 10, 10, time.Minute)
	if err != nil || !rep.Ready || rep.Pass2Upserted != 1 {
		t.Fatalf("Pass 2 skipped rotated generation gen-a (< gen-z): rep=%+v upserted=%v err=%v", rep, dbFake.upsertedIDs, err)
	}
}

func TestRunRelationshipReferenceCandidateKeyBackfillPass3VerifyingReOrphanLoop(t *testing.T) {
	t.Parallel()
	dbFake := newRRBackfillFakeDB()
	dbFake.keyRows = []relationshipReferenceOrphanCheckRow{{scopeID: "s-1", generationID: "g-1", factID: "o-1", isOrphan: true}}
	injected := false
	dbFake.onOrphanQuery = func(call int) {
		if call == 2 && !injected {
			injected = true
			dbFake.keyRows = append(dbFake.keyRows, relationshipReferenceOrphanCheckRow{scopeID: "s-1", generationID: "g-1", factID: "o-2", isOrphan: true})
		}
	}
	state := RelationshipReferenceCandidateKeyBackfillState{Pass1Done: true, Pass2Done: true}
	rep1, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 2, 10, time.Minute)
	if err != nil || rep1.Ready || state.Pass3Done || rep1.OrphansFound != 2 || rep1.OrphansDeleted != 2 || rep1.OrphansRemaining != 1 {
		t.Fatalf("verifying re-orphan step = (%+v, %v) state=%+v", rep1, err, state)
	}
	rep2, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 5, 10, time.Minute)
	if err != nil || !rep2.Ready || !rep2.MarkedReady || rep2.OrphansRemaining != 0 {
		t.Fatalf("clean verification = (%+v, %v)", rep2, err)
	}
}

func TestRunRelationshipReferenceCandidateKeyBackfillPass4LateV0ResetsAllPasses(t *testing.T) {
	t.Parallel()
	dbFake := newRRBackfillFakeDB()
	dbFake.v0IDs["f-late-v0"] = true
	state := RelationshipReferenceCandidateKeyBackfillState{Pass1Done: true, Pass2Done: true, Pass3Done: true}
	rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 10, 10, time.Minute)
	if err != nil || rep.Ready || rep.MarkedReady || dbFake.markReadyCalls != 0 || state.Pass1Done || state.Pass2Done || state.Pass3Done {
		t.Fatalf("Pass 4 late v0 must fail closed and reset ALL passes: rep=%+v err=%v markReady=%d state=%+v", rep, err, dbFake.markReadyCalls, state)
	}
	rep2, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 10, 10, time.Minute)
	if err != nil || !rep2.Ready || !rep2.MarkedReady || dbFake.pass1Calls == 0 || dbFake.partitionCalls == 0 || dbFake.pass3Calls == 0 {
		t.Fatalf("post-reset convergence = (%+v, %v) p1=%d p2=%d p3=%d", rep2, err, dbFake.pass1Calls, dbFake.partitionCalls, dbFake.pass3Calls)
	}
}

func TestRunRelationshipReferenceCandidateKeyBackfillPass1ErrorLabel(t *testing.T) {
	t.Parallel()
	dbFake := newRRBackfillFakeDB()
	dbFake.v0IDs["f-err-1"] = true
	dbFake.pass1LoadErr = errors.New("boom")
	_, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &RelationshipReferenceCandidateKeyBackfillState{}, 5, 10, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "load missing relationship reference facts by id") || strings.Contains(err.Error(), "security alert") {
		t.Fatalf("Pass 1 error = %v, want relationship reference label without security alert", err)
	}
}

func TestRunRelationshipReferenceCandidateKeyBackfillPassPostReadyRevocation(t *testing.T) {
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) })
	// Subcase A: bounded post-ready pass revokes marker, emits WARN, stays fail-closed until Pass 1..4 drain.
	dbFake := newRRBackfillFakeDB()
	dbFake.ready = true
	for _, id := range []string{"f-old-1", "f-old-2"} {
		dbFake.v0IDs[id] = true
		dbFake.facts[id] = rrFact(id, "s-1", "g-1", "content", at, false)
	}
	var state RelationshipReferenceCandidateKeyBackfillState
	rep1, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 1, 1, time.Minute)
	if err != nil || !rep1.MarkerRevoked || rep1.Ready || rep1.AlreadyReady || rep1.MarkedReady || dbFake.ready || dbFake.revokeReadyCalls != 1 {
		t.Fatalf("bounded post-ready revoke = (%+v, %v) ready=%v revokes=%d", rep1, err, dbFake.ready, dbFake.revokeReadyCalls)
	}
	if logged := logs.String(); !strings.Contains(logged, "level=WARN") ||
		!strings.Contains(logged, "event_name=relationship_reference_candidate_keys.readiness_marker_revoked") ||
		!strings.Contains(logged, "marker="+backfill.RelationshipReferenceCandidateKeyBackfillMarker) {
		t.Fatalf("missing revocation WARN log, got %q", logged)
	}
	rep2, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbFake, &state, 20, 10, time.Minute)
	if err != nil || rep2.MarkerRevoked || !rep2.Ready || !rep2.MarkedReady || !dbFake.ready || len(dbFake.v0IDs) != 0 {
		t.Fatalf("post-revoke convergence = (%+v, %v) ready=%v v0=%v", rep2, err, dbFake.ready, dbFake.v0IDs)
	}
	// Subcase B: single pass drains and re-stamps while preserving MarkerRevoked=true.
	dbOne := newRRBackfillFakeDB()
	dbOne.ready = true
	dbOne.v0IDs["f-old-one"] = true
	dbOne.facts["f-old-one"] = rrFact("f-old-one", "s-1", "g-1", "content", at, false)
	repOne, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbOne, nil, 20, 10, time.Minute)
	if err != nil || !repOne.MarkerRevoked || !repOne.Ready || !repOne.MarkedReady || repOne.AlreadyReady || dbOne.revokeReadyCalls != 1 || dbOne.markReadyCalls != 1 {
		t.Fatalf("single-pass revoke+restamp = (%+v, %v) revokes=%d marks=%d", repOne, err, dbOne.revokeReadyCalls, dbOne.markReadyCalls)
	}
	// Subcase C: post-ready revalidation probe error returns wrapped error without revoking.
	dbErr := newRRBackfillFakeDB()
	dbErr.ready = true
	dbErr.hasV0Err = errors.New("probe boom")
	if _, err := RunRelationshipReferenceCandidateKeyBackfillPass(context.Background(), dbErr, nil, 5, 10, time.Minute); err == nil || !strings.Contains(err.Error(), "probe boom") || dbErr.revokeReadyCalls != 0 || !dbErr.ready {
		t.Fatalf("post-ready probe err = %v revokes=%d ready=%v", err, dbErr.revokeReadyCalls, dbErr.ready)
	}
}
