// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestFactStoreOverlayAdaptersAndTier4Forwarders(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	q := &fake.ExecQueryer{}
	inst := &telemetry.Instruments{}
	logger := slog.Default()
	store := FactStore{database: q, instruments: inst, logger: logger}

	ovEnv := store.overlayEnv()
	if ovEnv.DB != q || ovEnv.Instruments != inst || ovEnv.Logger != logger {
		t.Fatalf("overlayEnv() = %+v", ovEnv)
	}

	// Round-trip target/telemetry/refusal adapters.
	target := deltaOverlayTarget{
		scopeID:          "s1",
		generationID:     "g1",
		commits:          deltachain.CommitsFor("b", "u"),
		baseCandidates:   []string{"b1"},
		deltaIncremental: true,
	}
	if rt := fromOverlayTarget(toOverlayTarget(target)); rt.scopeID != "s1" || !rt.deltaIncremental || rt.commits.UnionBase != "u" {
		t.Fatalf("target round-trip = %+v", rt)
	}
	if got := fromOverlayTargets(toOverlayTargets([]deltaOverlayTarget{target})); len(got) != 1 || got[0].generationID != "g1" {
		t.Fatalf("targets round-trip = %+v", got)
	}
	if gens, scan := deltaOverlayBaseGenerations([]deltaOverlayTarget{target}); !scan || len(gens) != 1 || gens[0] != "b1" {
		t.Fatalf("deltaOverlayBaseGenerations = (%v, %v)", gens, scan)
	}
	sink := store.manifestDeltaOverlayTelemetry(manifestDependencyReadPlain)
	if sink.read != manifestDependencyReadPlain || sink.spanEvent == "" {
		t.Fatalf("manifestDeltaOverlayTelemetry = %+v", sink)
	}
	xpSink := store.crossplaneDeltaOverlayTelemetry(crossplaneSatisfiedByReadXRD)
	if xpSink.read != crossplaneSatisfiedByReadXRD || xpSink.spanEvent == "" {
		t.Fatalf("crossplaneDeltaOverlayTelemetry = %+v", xpSink)
	}
	store.recordDeltaOverlayFailure(ctx, sink)
	store.recordManifestDependencyRead(ctx, listActivePackageManifestDependencyFactsQuery, time.Now(), 0)

	ref := []deltaOverlayRefusal{{target: target, outcome: deltaOverlayBaseMissing}}
	if fromRef := fromOverlayRefusals(toOverlayRefusals(ref)); len(fromRef) != 1 || fromRef[0].outcome != deltaOverlayBaseMissing {
		t.Fatalf("refusals round-trip = %+v", fromRef)
	}
	var mRef *ManifestDeltaBaseRefusedError
	if err := manifestDeltaOverlayRefusal(manifestDependencyReadPlain, ref); !errors.As(err, &mRef) {
		t.Fatalf("manifestDeltaOverlayRefusal = %v", err)
	}
	var cRef *CrossplaneDeltaBaseRefusedError
	if err := crossplaneDeltaOverlayRefusal(crossplaneSatisfiedByReadXRD, ref); !errors.As(err, &cRef) {
		t.Fatalf("crossplaneDeltaOverlayRefusal = %v", err)
	}

	// Nil-DB fail-closed checks on Tier-4 FactStore forwarders.
	nilStore := FactStore{}
	if _, err := nilStore.LoadActiveCodeCallSymbolDefinitionFacts(ctx, []string{"sym"}); err == nil {
		t.Fatal("LoadActiveCodeCallSymbolDefinitionFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveCrossplaneXRDFacts(ctx); err == nil {
		t.Fatal("ListActiveCrossplaneXRDFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveCrossplaneSatisfiedByFacts(ctx, "s1"); err == nil {
		t.Fatal("ListActiveCrossplaneSatisfiedByFacts(nil) expected error")
	}
	if _, err := nilStore.CrossplaneRedriveDeltaBaseGenerations(ctx); err == nil {
		t.Fatal("CrossplaneRedriveDeltaBaseGenerations(nil) expected error")
	}
	if _, err := nilStore.ListCrossplaneRedriveDeltaBaseTargetScopes(ctx, crossplanestore.CrossplaneRedriveTargetPage{}, []string{"b1"}); err == nil {
		t.Fatal("ListCrossplaneRedriveDeltaBaseTargetScopes(nil) expected error")
	}
	if _, err := nilStore.ListActiveJVMReachabilityFacts(ctx, contractsupply.JVMReachabilityFactFilter{RepositoryIDs: []string{"r1"}, APIPackages: []string{"org.a"}}); err == nil {
		t.Fatal("ListActiveJVMReachabilityFacts(nil) expected error")
	}
	if _, err := nilStore.ListActivePackageManifestDependencyFacts(ctx, []string{"npm"}, []string{"pkg"}); err == nil {
		t.Fatal("ListActivePackageManifestDependencyFacts(nil) expected error")
	}
	if _, _, err := nilStore.ListActivePackageManifestDependencyFactsWithRefusals(ctx, []string{"npm"}, []string{"pkg"}); err == nil {
		t.Fatal("ListActivePackageManifestDependencyFactsWithRefusals(nil) expected error")
	}

	// Snapshot + readDeltaOverlayTargets + overlayDeltaBaseWithRefusals error/happy paths.
	sentinel := errors.New("targets err")
	if _, err := (FactStore{database: &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}}).readDeltaOverlayTargets(ctx); !errors.Is(err, sentinel) {
		t.Fatalf("readDeltaOverlayTargets err = %v, want %v", err, sentinel)
	}
	qSnap := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{"s1", "d1", "c1", "", `["b1"]`, false}}}}}
	if err := (FactStore{database: qSnap}).withDeltaOverlaySnapshot(ctx, func(snap *deltaOverlaySnapshot) error {
		targets, err := snap.deltaTargets(ctx)
		if err != nil || len(targets) != 1 || targets[0].scopeID != "s1" {
			t.Fatalf("snap.deltaTargets = (%+v, %v)", targets, err)
		}
		got, refusals, err := snap.store.overlayDeltaBaseWithRefusals(ctx, sink, nil, []facts.Envelope{{FactID: "f1"}}, nil)
		if err != nil || len(refusals) != 0 || len(got) != 1 {
			t.Fatalf("overlayDeltaBaseWithRefusals = (%+v, %+v, %v)", got, refusals, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("withDeltaOverlaySnapshot = %v", err)
	}

	// Empty baseGenerations short-circuit on ListCrossplaneRedriveDeltaBaseTargetScopes.
	if scopes, err := store.ListCrossplaneRedriveDeltaBaseTargetScopes(ctx, crossplanestore.CrossplaneRedriveTargetPage{}, nil); err != nil || scopes != nil {
		t.Fatalf("ListCrossplaneRedriveDeltaBaseTargetScopes(empty) = (%v, %v)", scopes, err)
	}
}
