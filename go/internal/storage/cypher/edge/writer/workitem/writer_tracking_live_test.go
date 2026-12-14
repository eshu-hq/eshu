// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package workitem

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
)

// The TRACKED_BY claim proofs (#12263 F1) drive the production Writer's
// claim, guarded merge and retract, and release against Neo4j. Run them with
// the command in writer_live_test.go and -run '^TestLiveWorkItemTracking'.

// seedIncidents MERGEs one Incident per uid, stamped with the fixture scope
// so the fixture cleanup removes them.
func (f liveFixture) seedIncidents(t *testing.T, uids ...string) {
	t.Helper()
	for _, uid := range uids {
		f.exec.exec(t, `MERGE (i:Incident {uid: $uid}) SET i.scope_id = $scope`, map[string]any{"uid": uid, "scope": f.scope})
	}
}

// trackedBy returns the sorted Incident uids with a TRACKED_BY edge into uid.
func (f liveFixture) trackedBy(t *testing.T, uid string) []string {
	t.Helper()
	var out []string
	for _, inc := range f.incidentUIDs {
		n := f.exec.count(t, `MATCH (:Incident {uid: $inc})-[e:TRACKED_BY]->(:WorkItem {uid: $uid}) RETURN count(e) AS c`, map[string]any{"inc": inc, "uid": uid})
		if n > 0 {
			out = append(out, inc)
		}
	}
	slices.Sort(out)
	return out
}

// claimToken counts WorkItem uid nodes that still carry a tracking claim.
func (f liveFixture) claimTokens(t *testing.T, uid string) int64 {
	t.Helper()
	return f.exec.count(t, `MATCH (n:WorkItem {uid: $uid}) WHERE n.tracking_claim IS NOT NULL RETURN count(n) AS c`, map[string]any{"uid": uid})
}

// trackingFixture writes WorkItem A at token 5 and seeds two Incidents.
func trackingFixture(t *testing.T) (liveFixture, graphmodel.Fence) {
	t.Helper()
	f := openLive(t)
	f.incidentUIDs = []string{"incident-x-" + f.scope, "incident-y-" + f.scope}
	f.seedIncidents(t, f.incidentUIDs...)
	if _, err := f.writer.WriteWorkItemGraph(context.Background(), f.write([]graphmodel.Node{f.node(f.uidA, f.keyA, 5)})); err != nil {
		t.Fatal(err)
	}
	return f, graphmodel.Fence{GenerationID: "gen-1", Token: 5, ObservedAt: f.fenceAt}
}

func (f liveFixture) trackingRow(fence graphmodel.Fence, incidents ...string) []graphmodel.TrackingRow {
	return []graphmodel.TrackingRow{{UID: f.uidA, ScopeID: f.scope, Fence: fence, IncidentUIDs: incidents}}
}

// TestLiveWorkItemTrackingWrongClaimWritesNothing proves a write whose claim
// the node does not carry changes no edge and leaves the holder's claim, and
// the holder's write lands and releases its claim.
func TestLiveWorkItemTrackingWrongClaimWritesNothing(t *testing.T) {
	f, fence := trackingFixture(t)
	ctx := context.Background()
	x := f.incidentUIDs[0]
	claim, err := f.writer.ClaimIncidentTracking(ctx, f.trackingRow(fence), "claim-held")
	if err != nil || claim.Claimed != 1 || !claim.Counted {
		t.Fatalf("claim = %+v, err %v; want one counted claim", claim, err)
	}
	wrong, err := f.writer.WriteIncidentTracking(ctx, f.trackingRow(fence, x), "claim-other")
	if err != nil {
		t.Fatal(err)
	}
	if wrong.EdgesCreated != 0 || wrong.TrackingReleased != 0 || len(f.trackedBy(t, f.uidA)) != 0 || f.claimTokens(t, f.uidA) != 1 {
		t.Fatalf("wrong-claim write = %+v, edges %v; want nothing written and the held claim kept", wrong, f.trackedBy(t, f.uidA))
	}
	held, err := f.writer.WriteIncidentTracking(ctx, f.trackingRow(fence, x), "claim-held")
	if err != nil {
		t.Fatal(err)
	}
	if held.EdgesCreated != 1 || held.TrackingReleased != 1 || !slices.Equal(f.trackedBy(t, f.uidA), []string{x}) {
		t.Fatalf("held-claim write = %+v, edges %v; want the edge and one release", held, f.trackedBy(t, f.uidA))
	}
	if f.claimTokens(t, f.uidA) != 0 {
		t.Fatal("a finished write left its claim token on the node")
	}
}

// TestLiveWorkItemTrackingStaleFenceDoesNotClaim proves a claim whose row
// fence the stored node outranks claims nothing, so its write is inert.
func TestLiveWorkItemTrackingStaleFenceDoesNotClaim(t *testing.T) {
	f, fence := trackingFixture(t)
	ctx := context.Background()
	stale := fence
	stale.Token = 4
	claim, err := f.writer.ClaimIncidentTracking(ctx, f.trackingRow(stale), "claim-stale")
	if err != nil || claim.Claimed != 0 || !claim.Counted {
		t.Fatalf("stale claim = %+v, err %v; want zero claimed", claim, err)
	}
	if f.claimTokens(t, f.uidA) != 0 {
		t.Fatal("a stale-fence claim stamped its token")
	}
	if _, err := f.writer.WriteIncidentTracking(ctx, f.trackingRow(stale, f.incidentUIDs[0]), "claim-stale"); err != nil {
		t.Fatal(err)
	}
	if len(f.trackedBy(t, f.uidA)) != 0 {
		t.Fatal("a stale-fence write merged an edge")
	}
}

// TestLiveWorkItemTrackingRaceConverges races W and R attempts on one
// WorkItem for 250 iterations. R flips one incident's active state and then
// runs claim, read, write; W runs claim, read, write concurrently. Each read
// happens after its claim returns, as the projector does. After every
// iteration the TRACKED_BY set must equal the active set. A failed attempt
// retries with a fresh claim, as the queue does.
func TestLiveWorkItemTrackingRaceConverges(t *testing.T) {
	f, fence := trackingFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	active := map[string]bool{}
	read := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for uid, on := range active {
			if on {
				out = append(out, uid)
			}
		}
		slices.Sort(out)
		return out
	}
	attempt := func() error {
		var lastErr error
		for try := 0; try < 5; try++ {
			claim := rand.Text()
			if _, err := f.writer.ClaimIncidentTracking(ctx, f.trackingRow(fence), claim); err != nil {
				lastErr = err
				continue
			}
			if _, err := f.writer.WriteIncidentTracking(ctx, f.trackingRow(fence, read()...), claim); err != nil {
				lastErr = err
				continue
			}
			return nil
		}
		return fmt.Errorf("tracking attempt kept failing: %w", lastErr)
	}
	for i := 0; i < 250; i++ {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Add(2)
		go func() { defer wg.Done(); errs[0] = attempt() }()
		go func() {
			defer wg.Done()
			mu.Lock()
			uid := f.incidentUIDs[i%len(f.incidentUIDs)]
			active[uid] = !active[uid]
			mu.Unlock()
			errs[1] = attempt()
		}()
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
		if got, want := f.trackedBy(t, f.uidA), read(); !slices.Equal(got, want) {
			t.Fatalf("iteration %d: TRACKED_BY = %v, want the active set %v", i, got, want)
		}
	}
	if f.claimTokens(t, f.uidA) != 0 {
		t.Fatal("finished races left a claim token on the node")
	}
}
