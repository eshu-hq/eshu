// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

const (
	exposureLiveAccount = "111111111111"
	exposureLiveRegion  = "us-east-1"
	exposureLiveScope   = "aws:111111111111:us-east-1:inspector2"
	exposureLiveScope2  = "aws:111111111111:us-east-1:securityhub"
	exposureLiveOther   = "aws:111111111111:us-west-2:inspector2"
	exposurePublicTier  = "PUBLIC-DIRECT+REACHABLE"
	exposureViaLBTier   = "PUBLIC-VIA-LB+REACHABLE"
	exposurePrivateTier = "PRIVATE"
)

func exposureLivePostureRow(region, resourceID string, token int64, observed time.Time) cloudposture.PostureRow {
	return cloudposture.PostureRow{
		Provider: "aws", SourceService: "inspector2", AccountID: exposureLiveAccount, Region: region,
		ResourceType: "aws_ec2_instance", ResourceID: resourceID,
		ResourceARN: "arn:aws:ec2:" + region + ":" + exposureLiveAccount + ":instance/" + resourceID,
		ScanStatus:  "ACTIVE", CriticalCount: 1, TotalFindingsCount: 1,
		FencingToken: token, ObservedAt: observed,
	}
}

// fixedExposureResolver answers every key whose ResourceID is in byID and
// leaves every other key unresolved (fail-closed "").
func fixedExposureResolver(byID map[string]cloudposture.ResourceExposure) cloudposture.ExposureResolver {
	return func(_ context.Context, _ string, keys []cloudposture.ExposureResourceKey) (map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, error) {
		out := make(map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, len(keys))
		for _, k := range keys {
			if exp, ok := byID[k.ResourceID]; ok {
				out[k] = exp
			}
		}
		return out, nil
	}
}

func exposureRowsByScopeResource(t *testing.T, store *cloudposture.PostureStore) map[string]cloudposture.PostureRow {
	t.Helper()
	rows, err := store.List(context.Background(), cloudposture.PostureFilter{AccountID: exposureLiveAccount, Limit: 100})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	out := make(map[string]cloudposture.PostureRow, len(rows))
	for _, r := range rows {
		out[r.ScopeID+"|"+r.ResourceID] = r
	}
	return out
}

func writeExposureLivePostures(ctx context.Context, t *testing.T, store *cloudposture.PostureStore, scope, region, gen string, token int64, observed time.Time, ids ...string) {
	t.Helper()
	rows := make([]cloudposture.PostureRow, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, exposureLivePostureRow(region, id, token, observed))
	}
	if _, err := store.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: scope, GenerationID: gen, Complete: true,
		FencingToken: token, HasFencingToken: true, PruneWatermark: observed, Rows: rows,
	}); err != nil {
		t.Fatalf("posture write %s/%s: %v", scope, gen, err)
	}
}

func assertLiveExposure(t *testing.T, got map[string]cloudposture.PostureRow, key, tier string, ports []int32) {
	t.Helper()
	row, ok := got[key]
	if !ok {
		t.Fatalf("missing posture row %s in %v", key, got)
	}
	if row.ExposureTier != tier || !slices.Equal(row.OpenInternetPorts, ports) {
		t.Fatalf("%s exposure = (%q, %v), want (%q, %v)", key, row.ExposureTier, row.OpenInternetPorts, tier, ports)
	}
}

func TestPostureExposureReconcileLiveArrivalOrderAndMonotonicity(t *testing.T) {
	ctx, database := openCloudPostureProofDB(t)
	store := cloudposture.NewPostureStore(postgres.SQLDB{DB: database})
	t1 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	seedCloudPostureScope(ctx, t, database, exposureLiveScope, "gen-1", "gen-1", t1)
	seedCloudPostureScope(ctx, t, database, exposureLiveScope2, "gen-s1", "gen-s1", t1)
	seedCloudPostureScope(ctx, t, database, exposureLiveOther, "gen-w1", "gen-w1", t1)

	graph := map[string]cloudposture.ResourceExposure{
		"i-0123456789abcdef0": {ExposureTier: exposurePublicTier, OpenInternetPorts: []int32{22, 443}},
		"i-0123456789abcdef1": {ExposureTier: exposurePrivateTier, OpenInternetPorts: []int32{}},
		"i-0123456789abcdef3": {ExposureTier: exposureViaLBTier, OpenInternetPorts: []int32{443}},
	}

	// Exposure-first: the graph already carries exposure, but no posture row
	// exists yet. The reconcile is a no-op and must not insert anything.
	res, err := store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, fixedExposureResolver(graph))
	if err != nil || res.Candidates != 0 || res.Updated != 0 {
		t.Fatalf("exposure-first reconcile res=%+v err=%v, want zero candidates", res, err)
	}

	// Posture arrives with exposure_tier "" (the posture fact carries none).
	// i-...def2 has no verified exposure evidence and must stay unclassified.
	writeExposureLivePostures(ctx, t, store, exposureLiveScope, exposureLiveRegion, "gen-1", 10, t1,
		"i-0123456789abcdef0", "i-0123456789abcdef1", "i-0123456789abcdef2", "i-0123456789abcdef3")
	writeExposureLivePostures(ctx, t, store, exposureLiveScope2, exposureLiveRegion, "gen-s1", 10, t1, "i-0123456789abcdef0")
	writeExposureLivePostures(ctx, t, store, exposureLiveOther, "us-west-2", "gen-w1", 10, t1, "i-0123456789abcdef0")

	// The posture handler's post-commit reconcile (exposure-first arrival).
	res, err = store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, fixedExposureResolver(graph))
	if err != nil {
		t.Fatalf("reconcile after posture write: %v", err)
	}
	if res.Candidates != 4 || res.Classified != 3 || res.Updated != 4 {
		t.Fatalf("reconcile res=%+v, want Candidates=4 Classified=3 Updated=4 (two scopes share i-...def0)", res)
	}
	got := exposureRowsByScopeResource(t, store)
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef0", exposurePublicTier, []int32{22, 443})
	assertLiveExposure(t, got, exposureLiveScope2+"|i-0123456789abcdef0", exposurePublicTier, []int32{22, 443})
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef1", exposurePrivateTier, []int32{})
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef2", "", []int32{})
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef3", exposureViaLBTier, []int32{443})
	// The us-west-2 row is outside the reconciled region and stays untouched.
	assertLiveExposure(t, got, exposureLiveOther+"|i-0123456789abcdef0", "", []int32{})

	// Idempotent replay: the same graph state changes nothing.
	if res, err = store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, fixedExposureResolver(graph)); err != nil || res.Updated != 0 {
		t.Fatalf("idempotent reconcile res=%+v err=%v, want Updated=0", res, err)
	}

	// A newer posture generation (exposure_tier "") must never clobber the
	// projected exposure columns.
	seedCloudPostureScope(ctx, t, database, exposureLiveScope, "gen-2", "gen-2", t2)
	writeExposureLivePostures(ctx, t, store, exposureLiveScope, exposureLiveRegion, "gen-2", 20, t2,
		"i-0123456789abcdef0", "i-0123456789abcdef1", "i-0123456789abcdef2", "i-0123456789abcdef3")
	got = exposureRowsByScopeResource(t, store)
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef0", exposurePublicTier, []int32{22, 443})
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef3", exposureViaLBTier, []int32{443})
	if got[exposureLiveScope+"|i-0123456789abcdef0"].GenerationID != "gen-2" {
		t.Fatalf("posture columns were not refreshed by gen-2: %+v", got[exposureLiveScope+"|i-0123456789abcdef0"])
	}

	// Query layer: count_compute_posture(group_by="exposure_tier") and
	// list_compute_posture(exposure_tier=...) read these projected rows.
	groups, err := store.Rollup(ctx, cloudposture.PostureFilter{AccountID: exposureLiveAccount, Region: exposureLiveRegion}, "exposure_tier", 10)
	if err != nil {
		t.Fatalf("Rollup exposure_tier: %v", err)
	}
	counts := make(map[string]int64, len(groups))
	for _, g := range groups {
		counts[g.Key] = g.ResourceCount
	}
	want := map[string]int64{exposurePublicTier: 2, exposureViaLBTier: 1, exposurePrivateTier: 1, "UNKNOWN": 1}
	for k, v := range want {
		if counts[k] != v {
			t.Fatalf("Rollup exposure_tier counts = %v, want %v", counts, want)
		}
	}
	listed, err := store.List(ctx, cloudposture.PostureFilter{AccountID: exposureLiveAccount, ExposureTier: exposurePublicTier, Limit: 10})
	if err != nil || len(listed) != 2 {
		t.Fatalf("List exposure_tier=%s = %+v err=%v, want 2 rows", exposurePublicTier, listed, err)
	}
	for _, r := range listed {
		if r.ResourceID != "i-0123456789abcdef0" || !slices.Equal(r.OpenInternetPorts, []int32{22, 443}) {
			t.Fatalf("List exposure_tier row = %+v", r)
		}
	}

	// A newer verified exposure derivation downgrades monotonically, and a
	// retracted exposure (graph no longer carries a tier) fails closed to "".
	graph["i-0123456789abcdef0"] = cloudposture.ResourceExposure{ExposureTier: exposurePrivateTier, OpenInternetPorts: []int32{}}
	delete(graph, "i-0123456789abcdef3")
	res, err = store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, fixedExposureResolver(graph))
	if err != nil || res.Updated != 3 {
		t.Fatalf("downgrade reconcile res=%+v err=%v, want Updated=3", res, err)
	}
	got = exposureRowsByScopeResource(t, store)
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef0", exposurePrivateTier, []int32{})
	assertLiveExposure(t, got, exposureLiveScope2+"|i-0123456789abcdef0", exposurePrivateTier, []int32{})
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef3", "", []int32{})

	// A failing resolver aborts the whole reconcile without partial writes.
	boom := errors.New("graph unavailable")
	_, err = store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, func(context.Context, string, []cloudposture.ExposureResourceKey) (map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, error) {
		return nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("resolver failure err=%v, want wrapped %v", err, boom)
	}
	got = exposureRowsByScopeResource(t, store)
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef1", exposurePrivateTier, []int32{})
}

// TestPostureExposureReconcileLiveSerializesConcurrentProjections proves two
// reconciles for one (account, region) serialize on the advisory lock and
// that the resolver (the graph read) runs inside the lock, so a reconcile that
// started later can never be overwritten by an earlier one's stale read.
func TestPostureExposureReconcileLiveSerializesConcurrentProjections(t *testing.T) {
	ctx, database := openCloudPostureProofDB(t)
	store := cloudposture.NewPostureStore(postgres.SQLDB{DB: database})
	t1 := time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)
	seedCloudPostureScope(ctx, t, database, exposureLiveScope, "gen-1", "gen-1", t1)
	writeExposureLivePostures(ctx, t, store, exposureLiveScope, exposureLiveRegion, "gen-1", 10, t1, "i-0123456789abcdef0")

	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	var order []string
	resolverFor := func(label, tier string, ports []int32, before func()) cloudposture.ExposureResolver {
		return func(_ context.Context, _ string, keys []cloudposture.ExposureResourceKey) (map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, error) {
			mu.Lock()
			order = append(order, label)
			mu.Unlock()
			if before != nil {
				before()
			}
			out := map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure{}
			for _, k := range keys {
				out[k] = cloudposture.ResourceExposure{ExposureTier: tier, OpenInternetPorts: ports}
			}
			return out, nil
		}
	}
	first := resolverFor("first-read", exposurePublicTier, []int32{22}, func() {
		close(firstEntered)
		<-releaseFirst
	})
	second := resolverFor("second-read", exposurePrivateTier, []int32{}, nil)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, first)
		errs <- err
	}()
	<-firstEntered
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := store.ReconcileExposure(ctx, exposureLiveAccount, exposureLiveRegion, second)
		errs <- err
	}()
	// Give the second reconcile time to reach the advisory lock. It must not
	// run its graph read while the first holds the lock.
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	early := slices.Clone(order)
	mu.Unlock()
	if slices.Contains(early, "second-read") {
		t.Fatalf("second reconcile read the graph while the first held the lock: %v", early)
	}
	close(releaseFirst)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent reconcile: %v", err)
		}
	}
	if !slices.Equal(order, []string{"first-read", "second-read"}) {
		t.Fatalf("resolver order = %v, want first-read then second-read", order)
	}
	got := exposureRowsByScopeResource(t, store)
	assertLiveExposure(t, got, exposureLiveScope+"|i-0123456789abcdef0", exposurePrivateTier, []int32{})
}
