// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	ssmhostreducer "github.com/eshu-hq/eshu/go/internal/reducer/aws/ssm/host"
)

func testSSMAppEnvelope(factID, accountID, region, instanceID, captureTime, name, version, pkgID string) facts.Envelope {
	payload := map[string]any{
		"partition":      "aws",
		"account_id":     accountID,
		"region":         region,
		"instance_id":    instanceID,
		"resource_type":  "AWS::EC2::Instance",
		"source_type":    "AWS:Application",
		"schema_version": "1.0",
		"capture_time":   captureTime,
		"name":           name,
		"version":        version,
	}
	if pkgID != "" {
		payload["package_id"] = pkgID
	}
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "scope-aws-1",
		GenerationID: "gen-2",
		FactKind:     cloud.SSMHostApplicationFactKind,
		ObservedAt:   time.Date(2026, 10, 29, 22, 33, 2, 0, time.UTC),
		Payload:      payload,
	}
}

func testSSMPlatformEnvelope(
	factID, accountID, region, instanceID, sourceType, captureTime, observedTime, pName, pVer string,
) facts.Envelope {
	payload := map[string]any{
		"partition":        "aws",
		"account_id":       accountID,
		"region":           region,
		"instance_id":      instanceID,
		"resource_type":    "AWS::EC2::Instance",
		"platform_type":    "Linux",
		"platform_name":    pName,
		"platform_version": pVer,
		"source_type":      sourceType,
		"observation_time": observedTime,
	}
	if captureTime != "" {
		payload["capture_time"] = captureTime
	}
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "scope-aws-1",
		GenerationID: "gen-2",
		FactKind:     cloud.SSMHostPlatformFactKind,
		ObservedAt:   time.Date(2026, 10, 29, 22, 33, 2, 0, time.UTC),
		Payload:      payload,
	}
}

func testSSMBounds() ssmhostreducer.Bounds {
	return ssmhostreducer.Bounds{
		MaxCaptureAge:             24 * time.Hour,
		MaxCrossTypeSkew:          time.Hour,
		MaxPlatformObservationAge: 24 * time.Hour,
	}
}

func TestBuildInventoryIndexFreshPairedHost(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	envs := []facts.Envelope{
		testSSMAppEnvelope("app-1", "111111111111", "us-east-1", "i-001", "2026-10-29T22:31:19Z", "openssl", "3.0.8", "openssl"),
		testSSMPlatformEnvelope("plat-dii", "111111111111", "us-east-1", "i-001", "describe_instance_information", "", "2026-10-29T22:45:00Z", "AmazonLinux", "2023"),
		testSSMPlatformEnvelope("plat-inv", "111111111111", "us-east-1", "i-001", "ssm_inventory", "2026-10-29T22:31:19Z", "2026-10-29T22:33:02Z", "AmazonLinux", "2023"),
	}

	idx, err := BuildInventoryIndex(envs, testSSMBounds(), now)
	if err != nil {
		t.Fatalf("BuildInventoryIndex: %v", err)
	}
	if len(idx.Quarantined) != 0 {
		t.Fatalf("Quarantined = %+v, want empty", idx.Quarantined)
	}
	if len(idx.Hosts) != 1 {
		t.Fatalf("len(Hosts) = %d, want 1", len(idx.Hosts))
	}

	inv := idx.Hosts[0]
	if !inv.IsFreshCompleteCapture() {
		t.Fatalf("IsFreshCompleteCapture = false, AppVerdict = %+v", inv.AppVerdict)
	}
	if !inv.HasPairedPlatform() {
		t.Fatal("HasPairedPlatform = false, want true")
	}
	if got := inv.FreshApplications(); len(got) != 1 || *got[0].Name != "openssl" {
		t.Fatalf("FreshApplications = %+v, want [openssl]", got)
	}
	plat, ok := inv.BestPlatform()
	if !ok {
		t.Fatal("BestPlatform returned false, want true")
	}
	if plat.SourceType != "ssm_inventory" || plat.PlatformName == nil || *plat.PlatformName != "AmazonLinux" {
		t.Fatalf("BestPlatform = %+v, want AmazonLinux from ssm_inventory", plat)
	}
}

func TestBuildInventoryIndexStaleConflictedTombstoneAndQuarantined(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)

	tombApp := testSSMAppEnvelope("app-tomb", "111111111111", "us-east-1", "i-stale", "2026-10-29T22:31:19Z", "removed-pkg", "1.0", "")
	tombApp.IsTombstone = true

	badApp := facts.Envelope{
		FactID:   "app-bad",
		FactKind: cloud.SSMHostApplicationFactKind,
		Payload: map[string]any{
			"partition":      "aws",
			"account_id":     "111111111111",
			"region":         "us-east-1",
			"instance_id":    "i-bad",
			"resource_type":  "AWS::EC2::Instance",
			"source_type":    "AWS:Application",
			"schema_version": "1.0",
			// Missing required capture_time -> input_invalid quarantine.
		},
	}

	envs := []facts.Envelope{
		testSSMAppEnvelope("app-stale", "111111111111", "us-east-1", "i-stale", "2026-10-29T22:31:19Z", "openssl", "1.1.1", "openssl"),
		tombApp,
		badApp,
		testSSMPlatformEnvelope("plat-dii", "111111111111", "us-east-1", "i-stale", "describe_instance_information", "", "2026-10-29T22:33:02Z", "AmazonLinux", "2"),
		testSSMPlatformEnvelope("plat-c1", "111111111111", "us-east-1", "i-stale", "ssm_inventory", "2026-10-29T22:31:19Z", "2026-10-29T22:33:02Z", "AmazonLinux", "2"),
		testSSMPlatformEnvelope("plat-c2", "111111111111", "us-east-1", "i-stale", "ssm_inventory", "2026-10-29T22:31:19Z", "2026-10-29T22:33:02Z", "Ubuntu", "22.04"),
	}

	idx, err := BuildInventoryIndex(envs, testSSMBounds(), now)
	if err != nil {
		t.Fatalf("BuildInventoryIndex: %v", err)
	}
	if len(idx.Quarantined) != 1 || idx.Quarantined[0].FactID != "app-bad" || idx.Quarantined[0].Field != "capture_time" {
		t.Fatalf("Quarantined = %+v, want [app-bad missing capture_time]", idx.Quarantined)
	}
	if len(idx.Hosts) != 1 {
		t.Fatalf("len(Hosts) = %d, want 1", len(idx.Hosts))
	}

	inv := idx.Hosts[0]
	if inv.AppVerdict.Complete || !inv.AppVerdict.Stale {
		t.Fatalf("AppVerdict = %+v, want Complete=false Stale=true", inv.AppVerdict)
	}
	if inv.IsFreshCompleteCapture() {
		t.Fatal("IsFreshCompleteCapture = true for stale host, want false")
	}
	if got := inv.FreshApplications(); got != nil {
		t.Fatalf("FreshApplications = %+v for stale host, want nil", got)
	}
	if got := inv.CoherentApplications(); len(got) != 1 {
		t.Fatalf("CoherentApplications len = %d, want 1 (tombstone excluded)", len(got))
	}
	if len(inv.ConflictedPlatformSources) != 1 || inv.ConflictedPlatformSources[0] != "ssm_inventory" {
		t.Fatalf("ConflictedPlatformSources = %v, want [ssm_inventory]", inv.ConflictedPlatformSources)
	}
	if _, ok := inv.BestPlatform(); ok {
		t.Fatal("BestPlatform succeeded when only non-conflicted platform is stale, want false")
	}
	if plat, ok := inv.CoherentPlatform(); !ok || plat.SourceType != "describe_instance_information" || *plat.PlatformName != "AmazonLinux" {
		t.Fatalf("CoherentPlatform = (%+v, %v), want stale coherent describe_instance_information AmazonLinux", plat, ok)
	}
}

func TestBuildInventoryIndexHostTupleIsolationPermutationAndTuples(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	a1 := testSSMAppEnvelope("a-2", "222222222222", "us-west-2", "i-shared", "2026-10-29T22:31:19Z", "log4j-core", "2.14.1", "")
	a2 := testSSMAppEnvelope("a-1", "111111111111", "us-east-1", "i-shared", "2026-10-29T22:31:19Z", "openssl", "3.0.8", "")
	p1 := testSSMPlatformEnvelope("p-1", "111111111111", "us-east-1", "i-shared", "ssm_inventory", "2026-10-29T22:31:19Z", "2026-10-29T22:33:02Z", "AmazonLinux", "2023")

	idxA, err := BuildInventoryIndex([]facts.Envelope{a1, a2, p1}, testSSMBounds(), now)
	if err != nil {
		t.Fatalf("BuildInventoryIndex A: %v", err)
	}
	idxB, err := BuildInventoryIndex([]facts.Envelope{p1, a2, a1}, testSSMBounds(), now)
	if err != nil {
		t.Fatalf("BuildInventoryIndex B: %v", err)
	}
	if len(idxA.Hosts) != 2 || len(idxB.Hosts) != 2 {
		t.Fatalf("host counts = (%d, %d), want (2, 2)", len(idxA.Hosts), len(idxB.Hosts))
	}
	if idxA.Hosts[0].HostKey() != idxB.Hosts[0].HostKey() || idxA.Hosts[1].HostKey() != idxB.Hosts[1].HostKey() {
		t.Fatalf("host ordering differed across input permutations")
	}

	key1 := ssmhostreducer.HostKey(cloud.SSMHostTuple{Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-shared"})
	key2 := ssmhostreducer.HostKey(cloud.SSMHostTuple{Partition: "aws", AccountID: "222222222222", Region: "us-west-2", InstanceID: "i-shared"})
	if *idxA.ByHostKey[key1].Apps[0].Name != "openssl" || *idxA.ByHostKey[key2].Apps[0].Name != "log4j-core" {
		t.Fatalf("cross-account same instance_id collided: key1=%+v key2=%+v", idxA.ByHostKey[key1].Apps, idxA.ByHostKey[key2].Apps)
	}

	tuples, quarantined, err := HostTuplesFromEnvelopes([]facts.Envelope{a1, a2, p1})
	if err != nil {
		t.Fatalf("HostTuplesFromEnvelopes: %v", err)
	}
	if len(quarantined) != 0 || len(tuples) != 2 {
		t.Fatalf("tuples=(%d, quarantined=%d), want (2, 0)", len(tuples), len(quarantined))
	}

	badKind := facts.Envelope{FactID: "x", FactKind: "sbom.document"}
	if _, err := BuildInventoryIndex([]facts.Envelope{badKind}, testSSMBounds(), now); err == nil {
		t.Fatal("BuildInventoryIndex accepted non-SSM fact kind, want error")
	}
}
