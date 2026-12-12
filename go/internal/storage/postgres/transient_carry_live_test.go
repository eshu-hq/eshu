// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
)

// awsCarryBaseline commits and projects generation gen-1: guardduty has one
// active finding and one detector resource, securityhub has one active
// finding, and s3 has one bucket.
func awsCarryBaseline(p *awsCarryProof) time.Time {
	p.t.Helper()
	observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
	result := p.planAndCommit("gen-1", []facts.Envelope{
		awsCarryFinding("gen-1", "guardduty", "gd-1", "ACTIVE", observed),
		awsCarryResource("gen-1", "guardduty", "detector-1", observed),
		awsCarryFinding("gen-1", "securityhub", "sh-1", "ACTIVE", observed),
		awsCarryResource("gen-1", "s3", "bucket-1", observed),
	})
	if len(result.Facts) != 0 || result.StateWriter != nil {
		p.t.Fatalf("baseline carried %d rows, want none (no predecessor)", len(result.Facts))
	}
	return observed
}

// TestAWSCarryForwardPreservesThrottledServiceAcrossGenerationsLive is proof
// (a): guardduty throttles in two consecutive generations, and both its
// cloud_security_finding and aws_resource rows survive into each, with the
// warning fact present, byte-identical payloads, observed_at kept, fact ids
// rebound, and the finding reducer still treating the finding as active.
func TestAWSCarryForwardPreservesThrottledServiceAcrossGenerationsLive(t *testing.T) {
	p := openAWSCarryProof(t)
	observed := awsCarryBaseline(p)
	baseline := p.rows("gen-1")

	for _, step := range []struct{ generation, class string }{
		{"gen-2", "throttled"},
		{"gen-3", "network_timeout"},
	} {
		now := p.clock.Add(time.Minute)
		result := p.planAndCommit(step.generation, []facts.Envelope{
			awsCarryWarning(t, step.generation, "guardduty", step.class, now),
			awsCarryFinding(step.generation, "securityhub", "sh-1", "ACTIVE", now),
			awsCarryResource(step.generation, "s3", "bucket-1", now),
		})
		if len(result.Facts) != 2 {
			t.Fatalf("%s carried %d rows, want 2 (guardduty finding + detector)", step.generation, len(result.Facts))
		}
		got := p.rows(step.generation)
		if _, ok := got["aws_warning/warn:guardduty:us-east-1"]; !ok {
			t.Fatalf("%s lost its own aws_warning row", step.generation)
		}
		for _, key := range []string{"cloud_security_finding/guardduty:gd-1", "aws_resource/detector-1"} {
			carried, ok := got[key]
			if !ok {
				t.Fatalf("%s did not preserve %s", step.generation, key)
			}
			original := baseline[key]
			if carried.FactID == original.FactID {
				t.Fatalf("%s %s kept the predecessor fact_id %s", step.generation, key, original.FactID)
			}
			if carried.Payload != original.Payload || carried.SchemaVersion != original.SchemaVersion ||
				carried.SourceRecordID != original.SourceRecordID || carried.Tombstone != original.Tombstone ||
				!carried.ObservedAt.Equal(observed) {
				t.Fatalf("%s %s = %+v, want byte-identical to %+v", step.generation, key, carried, original)
			}
		}
		var markers []map[string]any
		if err := json.Unmarshal([]byte(p.marker(step.generation)), &markers); err != nil || len(markers) != 1 {
			t.Fatalf("%s marker = %q (err %v), want one marker", step.generation, p.marker(step.generation), err)
		}
		if markers[0]["service_kind"] != "guardduty" || markers[0]["error_class"] != step.class ||
			markers[0]["carried_facts"] != float64(2) || markers[0]["region"] != "us-east-1" {
			t.Fatalf("%s marker = %v", step.generation, markers[0])
		}
		retracts := p.reduceFindings(step.generation, []string{"guardduty", "securityhub"})
		if len(retracts["guardduty"]) != 1 || len(retracts["securityhub"]) != 1 {
			t.Fatalf("%s retract active UIDs = %v, want guardduty and securityhub each still active", step.generation, retracts)
		}
	}
	if source := p.markerSource("gen-3"); source != "gen-2" {
		t.Fatalf("gen-3 marker source = %q, want chained carry from gen-2", source)
	}
}

// TestAWSCarryForwardStillRetractsWhenNotTransientLive covers proofs (b),
// (c), and (d): none of these generations carries, and the finding reducer
// retracts exactly what it retracted before #12471.
func TestAWSCarryForwardStillRetractsWhenNotTransientLive(t *testing.T) {
	cases := []struct {
		name string
		own  func(p *awsCarryProof, generation string, now time.Time) []facts.Envelope
		// wantGuardDuty is the number of guardduty finding UIDs still active.
		wantGuardDuty int
	}{
		{
			// (b) guardduty answered and the finding is now closed.
			name: "closed finding", wantGuardDuty: 0,
			own: func(_ *awsCarryProof, g string, now time.Time) []facts.Envelope {
				return []facts.Envelope{
					awsCarryFinding(g, "guardduty", "gd-1", "ARCHIVED", now),
					awsCarryResource(g, "guardduty", "detector-1", now),
					awsCarryFinding(g, "securityhub", "sh-1", "ACTIVE", now),
					awsCarryResource(g, "s3", "bucket-1", now),
				}
			},
		},
		{
			// (c) guardduty answered with zero findings.
			name: "clean zero-finding reconcile", wantGuardDuty: 0,
			own: func(_ *awsCarryProof, g string, now time.Time) []facts.Envelope {
				return []facts.Envelope{
					awsCarryResource(g, "guardduty", "detector-1", now),
					awsCarryFinding(g, "securityhub", "sh-1", "ACTIVE", now),
					awsCarryResource(g, "s3", "bucket-1", now),
				}
			},
		},
		{
			// (d) guardduty was denied: a real answer, never carried.
			name: "access denied", wantGuardDuty: 0,
			own: func(p *awsCarryProof, g string, now time.Time) []facts.Envelope {
				return []facts.Envelope{
					awsCarryWarning(p.t, g, "guardduty", "access_denied", now),
					awsCarryFinding(g, "securityhub", "sh-1", "ACTIVE", now),
					awsCarryResource(g, "s3", "bucket-1", now),
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := openAWSCarryProof(t)
			awsCarryBaseline(p)
			result := p.planAndCommit("gen-2", tc.own(p, "gen-2", p.clock.Add(time.Minute)))
			if len(result.Facts) != 0 || result.StateWriter != nil {
				t.Fatalf("carried %d rows, want none", len(result.Facts))
			}
			if marker := p.marker("gen-2"); marker != "" {
				t.Fatalf("marker = %s, want none", marker)
			}
			retracts := p.reduceFindings("gen-2", []string{"guardduty", "securityhub"})
			guardduty, ok := retracts["guardduty"]
			if !ok || len(guardduty) != tc.wantGuardDuty {
				t.Fatalf("guardduty retract active UIDs = %v (called %v), want %d", guardduty, ok, tc.wantGuardDuty)
			}
			if len(retracts["securityhub"]) != 1 {
				t.Fatalf("securityhub active UIDs = %v, want unchanged single finding", retracts["securityhub"])
			}
		})
	}
}

// TestAWSCarryForwardRefusesWhenPredecessorChangesLive is proof (i): a newer
// pending generation lands between the carry read and the commit. The
// verification writer refuses inside the commit transaction with a
// retryable ErrSourceChanged, and neither the generation row nor any of its
// facts commit.
func TestAWSCarryForwardRefusesWhenPredecessorChangesLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryBaseline(p)
	now := p.clock.Add(time.Minute)
	own := []facts.Envelope{
		awsCarryWarning(t, "gen-3", "guardduty", "throttled", now),
		awsCarryResource("gen-3", "s3", "bucket-1", now),
	}
	result := p.plan("gen-3", own)
	if len(result.Facts) != 2 || result.StateWriter == nil {
		t.Fatalf("plan carried %d rows (writer %v), want 2 with a writer", len(result.Facts), result.StateWriter != nil)
	}
	// Another claim commits gen-2 after the read: the source is now stale.
	if err := p.commit("gen-2", []facts.Envelope{
		awsCarryFinding("gen-2", "guardduty", "gd-1", "ACTIVE", now),
		awsCarryResource("gen-2", "guardduty", "detector-1", now),
		awsCarryResource("gen-2", "s3", "bucket-1", now),
	}, nil); err != nil {
		t.Fatalf("commit interleaved gen-2: %v", err)
	}

	err := p.commit("gen-3", append(slices.Clone(own), result.Facts...), result.StateWriter)
	if !errors.Is(err, awscarry.ErrSourceChanged) {
		t.Fatalf("commit gen-3 error = %v, want ErrSourceChanged", err)
	}
	var terminal interface{ TerminalFailure() bool }
	if errors.As(err, &terminal) && terminal.TerminalFailure() {
		t.Fatalf("commit gen-3 error is terminal, want retryable: %v", err)
	}
	if p.generationExists("gen-3") {
		t.Fatal("gen-3 generation row committed after the source moved")
	}
	if rows := p.rows("gen-3"); len(rows) != 0 {
		t.Fatalf("gen-3 committed %d fact rows after the source moved", len(rows))
	}

	// The retry re-plans against the new predecessor and commits.
	retry := p.plan("gen-3", own)
	if err := p.commit("gen-3", append(slices.Clone(own), retry.Facts...), retry.StateWriter); err != nil {
		t.Fatalf("retry gen-3: %v", err)
	}
	if source := p.markerSource("gen-3"); source != "gen-2" {
		t.Fatalf("retry marker source = %q, want gen-2", source)
	}
}

// TestAWSCarryForwardReaderPlanLive records EXPLAIN (ANALYZE, BUFFERS) for
// both shipped carry reader statements (readCarrySourceQuery for standard
// slices and readCarrySourceFixedServiceQuery for an active sole-loader
// Trusted Advisor slice) over a relationship-heavy seeded volume that also
// holds Trusted Advisor check and resource rows, and asserts each reaches
// fact_records through an index bounded by scope and generation, scans neither
// table sequentially, and does not spill to disk. It runs each statement twice:
// once as the planner chooses, and once with enable_hashjoin off inside the
// transaction, which forces the nested-loop shape that materialized every
// candidate row and spilled before the service prefilter, so that shape is
// exercised on every run and not only when ANALYZE sampling happens to pick it.
func TestAWSCarryForwardReaderPlanLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryBaseline(p)
	seedCarryPlanVolume(t, p)
	seedCarryFixedServicePlanRows(t, p)

	standardSlice := []awscarry.Slice{{ServiceKind: "guardduty", Region: awsCarryRegion, ErrorClass: "throttled"}}
	fixedSlice := []awscarry.Slice{{
		ServiceKind: awscarry.ServiceTrustedAdvisor, Region: awsCarryRegion, ErrorClass: "throttled", SoleLoader: true,
	}}
	reader, err := carry.NewStore(SQLDB{DB: p.database})
	if err != nil {
		t.Fatalf("carry.NewStore() error = %v", err)
	}
	fixedSource, err := reader.ReadCarrySource(context.Background(), awscarry.SourceQuery{
		ScopeID: awsCarryScopeID, GenerationID: "gen-2", Selectors: awscarry.Selectors(),
		Slices: fixedSlice, GlobalRegion: awscarry.GlobalRegion,
	})
	if err != nil || fixedSource.GenerationID != "gen-1" || len(fixedSource.Facts) != 200 {
		t.Fatalf("fixed-service ReadCarrySource() = %d rows of %q (err %v), want 200 TA rows of gen-1",
			len(fixedSource.Facts), fixedSource.GenerationID, err)
	}

	standardKinds := []string{"aws_relationship"}
	fixedKinds := []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind}
	for _, mode := range []struct {
		name              string
		carrySlices       []awscarry.Slice
		wantArgs          int
		wantStandardKinds []string
		wantFixedKinds    []string
		disableHash       bool
		wantNestLoop      bool
	}{
		{name: "planner choice", carrySlices: standardSlice, wantArgs: 9, wantStandardKinds: standardKinds},
		{name: "hash join disabled", carrySlices: standardSlice, wantArgs: 9, wantStandardKinds: standardKinds, disableHash: true, wantNestLoop: true},
		{name: "fixed_service_planner_choice", carrySlices: fixedSlice, wantArgs: 11, wantStandardKinds: standardKinds, wantFixedKinds: fixedKinds},
		{name: "fixed_service_hash_join_disabled", carrySlices: fixedSlice, wantArgs: 11, wantStandardKinds: standardKinds, wantFixedKinds: fixedKinds, disableHash: true, wantNestLoop: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			plan := explainCarryReader(t, p, mode.carrySlices, mode.wantArgs, mode.wantStandardKinds, mode.wantFixedKinds, mode.disableHash)
			t.Logf("carry reader plan (%s):\n%s", mode.name, plan)
			assertCarryPlanBounded(t, plan, mode.wantNestLoop)
		})
	}
}

// assertCarryPlanBounded fails a reader plan that is not bounded by the source
// generation, seq-scans fact_records or scope_generations, or spills to disk.
// With wantNestLoop the plan must also have the nested-loop shape.
func assertCarryPlanBounded(t *testing.T, plan string, wantNestLoop bool) {
	t.Helper()
	if wantNestLoop {
		// The leg exists to exercise the nested-loop shape, so it must
		// see one: no Hash Join, no Merge Join (the other join methods
		// the planner could fall back to), and a Nested Loop present.
		for _, join := range []string{"Hash Join", "Merge Join"} {
			if strings.Contains(plan, join) {
				t.Fatalf("hash join disabled but the plan still has a %s, not the nested-loop shape", join)
			}
		}
		if !strings.Contains(plan, "Nested Loop") {
			t.Fatal("hash join disabled but the plan has no Nested Loop")
		}
	}
	// Both indexes lead with (scope_id, generation_id); ANALYZE sampling
	// picks one or the other between runs, and either bounds the read to
	// the source generation.
	if !strings.Contains(plan, "fact_records_scope_generation_idx") &&
		!strings.Contains(plan, "fact_records_scope_generation_keyset_idx") {
		t.Fatal("carry reader plan does not reach fact_records through a (scope_id, generation_id) index")
	}
	// The source lookup may use either scope_generations index that bounds
	// it (the scope-latest lookup or the pending/active partial index); it
	// must not scan the whole generation history.
	for _, table := range []string{"fact_records", "scope_generations"} {
		if strings.Contains(plan, "Seq Scan on "+table) {
			t.Fatalf("carry reader plan seq-scans %s", table)
		}
	}
	// Without the service prefilter the nested-loop shape materialized
	// every candidate row and rescanned it per selector, spilling to disk.
	if strings.Contains(plan, "temp read") || strings.Contains(plan, "Storage: Disk") {
		t.Fatal("carry reader plan spills to disk")
	}
}

// errCarryQueryCaptured stops the carry store after it hands over its query.
var errCarryQueryCaptured = errors.New("carry query captured")

// carryQueryCapture records the exact statement and arguments the production
// carry.Store sends, so the plan below explains the shipped query verbatim.
type carryQueryCapture struct {
	query string
	args  []any
}

func (c *carryQueryCapture) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	c.query, c.args = query, args
	return nil, errCarryQueryCaptured
}

// seedCarryPlanVolume adds 50 noise scopes with 101 superseded generations
// each (400 fact rows in one of them), 200 superseded history generations in
// the proof scope, 4,000 aws_resource rows of another AWS service, and a
// relationship-heavy source: 8,000 ec2 aws_relationship rows plus 200
// guardduty aws_relationship rows the slice matches, all in the proof scope's
// gen-1, so the planner sees populated scope_generations and fact_records
// tables instead of a handful of rows.
func seedCarryPlanVolume(t *testing.T, p *awsCarryProof) {
	t.Helper()
	ctx := context.Background()
	statements := []string{
		`INSERT INTO ingestion_scopes
		 SELECT (jsonb_populate_record(NULL::ingestion_scopes, to_jsonb(s)
		   || jsonb_build_object('scope_id', 'noise-' || g, 'active_generation_id', NULL))).*
		 FROM ingestion_scopes s, generate_series(1, 50) g WHERE s.scope_id = '` + awsCarryScopeID + `'`,
		`INSERT INTO scope_generations
		 SELECT (jsonb_populate_record(NULL::scope_generations, to_jsonb(sg)
		   || jsonb_build_object('scope_id', 'noise-' || g, 'generation_id', 'noise-gen-' || g, 'status', 'superseded'))).*
		 FROM scope_generations sg, generate_series(1, 50) g WHERE sg.generation_id = 'gen-1'`,
		`INSERT INTO fact_records
		 SELECT (jsonb_populate_record(NULL::fact_records, to_jsonb(f)
		   || jsonb_build_object('scope_id', 'noise-' || g, 'generation_id', 'noise-gen-' || g,
		        'fact_id', f.fact_id || '-noise-' || g || '-' || n, 'stable_fact_key', f.stable_fact_key || '-' || n))).*
		 FROM fact_records f, generate_series(1, 50) g, generate_series(1, 100) n WHERE f.generation_id = 'gen-1'`,
		`INSERT INTO scope_generations
		 SELECT (jsonb_populate_record(NULL::scope_generations, to_jsonb(sg)
		   || jsonb_build_object('scope_id', 'noise-' || g, 'generation_id', 'noise-gen-' || g || '-' || h,
		        'status', 'superseded', 'ingested_at', sg.ingested_at - make_interval(hours => h)))).*
		 FROM scope_generations sg, generate_series(1, 50) g, generate_series(1, 100) h WHERE sg.generation_id = 'gen-1'`,
		`INSERT INTO scope_generations
		 SELECT (jsonb_populate_record(NULL::scope_generations, to_jsonb(sg)
		   || jsonb_build_object('generation_id', 'history-gen-' || h,
		        'status', 'superseded', 'ingested_at', sg.ingested_at - make_interval(hours => h)))).*
		 FROM scope_generations sg, generate_series(1, 200) h WHERE sg.generation_id = 'gen-1'`,
		`INSERT INTO fact_records
		 SELECT (jsonb_populate_record(NULL::fact_records, to_jsonb(f)
		   || jsonb_build_object('fact_id', f.fact_id || '-ec2-' || n, 'stable_fact_key', 'ec2-' || n,
		        'payload', f.payload || jsonb_build_object('service_kind', 'ec2')))).*
		 FROM fact_records f, generate_series(1, 4000) n
		 WHERE f.generation_id = 'gen-1' AND f.stable_fact_key = 'bucket-1'`,
		`INSERT INTO fact_records
		 SELECT (jsonb_populate_record(NULL::fact_records, to_jsonb(f)
		   || jsonb_build_object('fact_id', f.fact_id || '-rel-' || n, 'fact_kind', 'aws_relationship',
		        'stable_fact_key', 'rel-' || n,
		        'payload', f.payload || jsonb_build_object('service_kind', CASE WHEN n <= 200 THEN 'guardduty' ELSE 'ec2' END,
		          'relationship_type', 'proof_edge', 'source_resource_id', 'src-' || n, 'target_resource_id', 'dst-' || n)))).*
		 FROM fact_records f, generate_series(1, 8200) n
		 WHERE f.generation_id = 'gen-1' AND f.stable_fact_key = 'bucket-1'`,
		`ANALYZE ingestion_scopes`, `ANALYZE scope_generations`, `ANALYZE fact_records`,
	}
	for _, statement := range statements {
		if _, err := p.database.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed plan volume: %v\n%s", err, statement)
		}
	}
}

// seedCarryFixedServicePlanRows adds 100 cloud_trusted_advisor_check rows
// (no payload region) and 100 cloud_trusted_advisor_resource rows (eu-west-1)
// to gen-1 after seedCarryPlanVolume, so readCarrySourceFixedServiceQuery
// exercises fixed-service matching alongside the relationship-heavy corpus.
func seedCarryFixedServicePlanRows(t *testing.T, p *awsCarryProof) {
	t.Helper()
	for _, statement := range []string{
		`INSERT INTO fact_records
		 SELECT (jsonb_populate_record(NULL::fact_records, to_jsonb(f)
		   || jsonb_build_object(
		        'fact_id', f.fact_id || '-ta-' || n,
		        'fact_kind', CASE WHEN n <= 100 THEN 'cloud_trusted_advisor_check' ELSE 'cloud_trusted_advisor_resource' END,
		        'stable_fact_key', 'ta-' || n,
		        'payload', CASE WHEN n <= 100
		          THEN jsonb_build_object('account_id', '123456789012', 'dedup_key', 'ta-' || n, 'status', 'warning')
		          ELSE jsonb_build_object('account_id', '123456789012', 'dedup_key', 'ta-' || n, 'status', 'warning', 'region', 'eu-west-1')
		        END))).*
		 FROM fact_records f, generate_series(1, 200) n
		 WHERE f.scope_id = '` + awsCarryScopeID + `' AND f.generation_id = 'gen-1' AND f.stable_fact_key = 'bucket-1'`,
		`ANALYZE fact_records`,
	} {
		if _, err := p.database.ExecContext(context.Background(), statement); err != nil {
			t.Fatalf("seed fixed-service plan rows: %v\n%s", err, statement)
		}
	}
}

// explainCarryReader captures the production reader statement for carrySlices
// planned as gen-2, verifies its argument shape and selector kinds, then
// explains it inside a transaction. With disableHashJoin the transaction runs
// SET LOCAL enable_hashjoin = off first, so the planner must pick a nested loop.
func explainCarryReader(
	t *testing.T, p *awsCarryProof, carrySlices []awscarry.Slice,
	wantArgs int, wantStandardKinds, wantFixedKinds []string, disableHashJoin bool,
) string {
	t.Helper()
	plan, args := explainCarryQuery(t, p, awscarry.SourceQuery{
		ScopeID: awsCarryScopeID, GenerationID: "gen-2", Selectors: awscarry.Selectors(),
		Slices: carrySlices, GlobalRegion: awscarry.GlobalRegion,
	}, disableHashJoin)
	if len(args) != wantArgs {
		t.Fatalf("reader arg count = %d, want %d", len(args), wantArgs)
	}
	selectorKinds := fmt.Sprint(args[2])
	for _, kind := range wantStandardKinds {
		if !strings.Contains(selectorKinds, kind) {
			t.Fatalf("reader standard selector kinds %v do not include %s", args[2], kind)
		}
	}
	if len(wantFixedKinds) > 0 {
		fixedKinds := fmt.Sprint(args[9])
		for _, kind := range wantFixedKinds {
			if !strings.Contains(fixedKinds, kind) {
				t.Fatalf("reader fixed selector kinds %v do not include %s", args[9], kind)
			}
		}
	}
	return plan
}

// explainCarryQuery captures the production reader statement for query, then
// explains it inside a transaction, returning the plan and the arguments.
func explainCarryQuery(
	t *testing.T, p *awsCarryProof, query awscarry.SourceQuery, disableHashJoin bool,
) (string, []any) {
	t.Helper()
	capture := &carryQueryCapture{}
	reader, err := carry.NewStore(capture)
	if err != nil {
		t.Fatalf("carry.NewStore(capture) error = %v", err)
	}
	if _, err = reader.ReadCarrySource(context.Background(), query); !errors.Is(err, errCarryQueryCaptured) {
		t.Fatalf("ReadCarrySource(capture) error = %v, want the capture sentinel", err)
	}
	tx, err := p.database.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin explain transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if disableHashJoin {
		if _, err := tx.ExecContext(context.Background(), `SET LOCAL enable_hashjoin = off`); err != nil {
			t.Fatalf("disable hash join: %v", err)
		}
	}
	rows, err := tx.QueryContext(context.Background(), "EXPLAIN (ANALYZE, BUFFERS) "+capture.query, capture.args...)
	if err != nil {
		t.Fatalf("explain carry reader: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate plan: %v", err)
	}
	return strings.Join(lines, "\n"), capture.args
}
