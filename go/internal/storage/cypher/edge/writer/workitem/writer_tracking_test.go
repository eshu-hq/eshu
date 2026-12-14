// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func trackingRows() []graphmodel.TrackingRow {
	return []graphmodel.TrackingRow{
		{UID: "work_item:b", ScopeID: "jira:acme", Fence: graphmodel.Fence{GenerationID: "g", Token: 1, ObservedAt: observed}, IncidentUIDs: []string{"i2", "i1"}},
		{UID: "work_item:a", ScopeID: "jira:acme", Fence: graphmodel.Fence{GenerationID: "g", Token: 1, ObservedAt: observed}},
	}
}

func TestWriteIncidentTrackingMergesRetractsAndReleasesTheFullSet(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if _, err := NewWorkItemGraphWriter(exec, 0).WriteIncidentTracking(context.Background(), trackingRows(), "claim-1"); err != nil {
		t.Fatal(err)
	}
	if got := summaries(exec.stmts); !slices.Equal(got, []string{"rows=2 tracked_by_merge", "rows=2 tracked_by_retract", "rows=2 tracking_release"}) {
		t.Fatalf("statements = %v", got)
	}
	params := exec.stmts[1].Parameters["rows"].([]map[string]any)
	if params[0]["uid"] != "work_item:a" || len(params[0]["incident_uids"].([]string)) != 0 {
		t.Fatalf("empty tracking row = %+v, want it present so its edges retract", params[0])
	}
	if !slices.Equal(params[1]["incident_uids"].([]string), []string{"i1", "i2"}) || params[1]["evidence_source"] != graphmodel.EvidenceSourceTracking {
		t.Fatalf("tracking row = %+v", params[1])
	}
	for _, s := range exec.stmts {
		for _, row := range s.Parameters["rows"].([]map[string]any) {
			if row["claim"] != "claim-1" {
				t.Fatalf("%s row claim = %v, want the write's claim", s.Cypher, row["claim"])
			}
		}
	}
}

func TestClaimIncidentTrackingBindsTheClaimAndReportsCounts(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	got, err := NewWorkItemGraphWriter(exec, 0).ClaimIncidentTracking(context.Background(), trackingRows(), "claim-1")
	if err != nil {
		t.Fatal(err)
	}
	if steps := summaries(exec.stmts); !slices.Equal(steps, []string{"rows=2 tracking_claim"}) || exec.stmts[0].Cypher != TrackingClaimCypher {
		t.Fatalf("claim statements = %v", steps)
	}
	if got.Counted {
		t.Fatal("an executor without counted writes must report Counted=false")
	}
	counted := &countedExecutor{perCall: 1}
	writer := NewWorkItemGraphWriter(counted, 1)
	claim, err := writer.ClaimIncidentTracking(context.Background(), trackingRows(), "claim-2")
	if err != nil {
		t.Fatal(err)
	}
	if claim != (graphmodel.ClaimResult{Claimed: 2, Counted: true}) {
		t.Fatalf("claim = %+v, want two claimed over two batches", claim)
	}
	stats, err := writer.WriteIncidentTracking(context.Background(), trackingRows(), "claim-2")
	if err != nil {
		t.Fatal(err)
	}
	if stats.TrackingReleased != 2 || stats.FenceRejected != 0 {
		t.Fatalf("write stats = %+v, want two released and no fence count", stats)
	}
	for _, s := range counted.counted {
		if _, leaked := s.Parameters[countedKey]; leaked {
			t.Fatalf("writer-internal marker reached the executor: %s", s.Cypher)
		}
	}
}

func TestTrackingRejectsBlankClaimOrFence(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	writer := NewWorkItemGraphWriter(exec, 0)
	if _, err := writer.ClaimIncidentTracking(context.Background(), trackingRows(), " "); err == nil {
		t.Fatal("a blank claim must be rejected")
	}
	if _, err := writer.WriteIncidentTracking(context.Background(), trackingRows(), ""); err == nil {
		t.Fatal("a blank claim must be rejected")
	}
	if err := writer.ReleaseIncidentTracking(context.Background(), trackingRows(), " "); err == nil {
		t.Fatal("a blank claim must be rejected on release")
	}
	if _, err := writer.WriteIncidentTracking(context.Background(), []graphmodel.TrackingRow{{UID: "work_item:a"}}, "c"); err == nil {
		t.Fatal("a tracking row without a fence generation must be rejected")
	}
	if len(exec.stmts) != 0 {
		t.Fatalf("rejected input ran %d statements", len(exec.stmts))
	}
}

func TestReleaseIncidentTrackingRunsClaimScopedRelease(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if err := NewWorkItemGraphWriter(exec, 0).ReleaseIncidentTracking(context.Background(), trackingRows(), "claim-err"); err != nil {
		t.Fatal(err)
	}
	if len(exec.stmts) != 1 || exec.stmts[0].Cypher != TrackingReleaseCypher {
		t.Fatalf("release stmts = %#v, want single TrackingReleaseCypher", exec.stmts)
	}
	for _, row := range exec.stmts[0].Parameters["rows"].([]map[string]any) {
		if row["claim"] != "claim-err" {
			t.Fatalf("release row claim = %v, want claim-err", row["claim"])
		}
	}
}

// TestTrackingStatementsLockBeforeEveryGuardRead pins the F1 statement
// shape: each tracking statement takes the WorkItem write lock before it
// reads any guard property; merge, retract, and release require the claim;
// claim and release report a counted column.
func TestTrackingStatementsLockBeforeEveryGuardRead(t *testing.T) {
	t.Parallel()
	const lock = "MATCH (n:WorkItem {uid: row.uid})\nSET n._tracking_lock = true\nREMOVE n._tracking_lock\nWITH n, row\nWHERE "
	statements := map[string]string{
		"claim": TrackingClaimCypher, "merge": TrackedByMergeCypher,
		"retract": TrackedByRetractCypher, "release": TrackingReleaseCypher,
	}
	for name, c := range statements {
		at := strings.Index(c, lock)
		if at < 0 {
			t.Fatalf("%s does not open with the lock prefix:\n%s", name, c)
		}
		for _, guard := range []string{"n.generation_id", "n.fencing_token", "n.observed_at_ns", "n.tracking_claim"} {
			if first := strings.Index(c, guard); first >= 0 && first < at+len(lock) {
				t.Errorf("%s reads %s before the lock:\n%s", name, guard, c)
			}
		}
	}
	for name, c := range map[string]string{"merge": TrackedByMergeCypher, "retract": TrackedByRetractCypher} {
		if !strings.Contains(c, "WHERE "+fenceIsWinner+" AND n.tracking_claim = row.claim\n") {
			t.Errorf("%s is not gated on the fence and the claim:\n%s", name, c)
		}
	}
	if !strings.Contains(TrackingClaimCypher, "WHERE "+fenceIsWinner+"\nSET n.tracking_claim = row.claim") {
		t.Errorf("claim must stamp the token only on the fence winner:\n%s", TrackingClaimCypher)
	}
	if !strings.Contains(TrackingReleaseCypher, "WHERE n.tracking_claim = row.claim\nREMOVE n.tracking_claim") {
		t.Errorf("release must remove only its own token:\n%s", TrackingReleaseCypher)
	}
	for _, c := range []string{TrackingClaimCypher, TrackingReleaseCypher} {
		if !strings.HasSuffix(c, "RETURN count(n) AS "+sourcecypher.MatchedCountColumn) {
			t.Errorf("statement does not report its counted column:\n%s", c)
		}
	}
}
