// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"testing"
	"time"
)

func TestAssessHostsEvaluatesFreshStaleAndConflictingStreams(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	freshCapture := now.Add(-30 * time.Minute).Format(time.RFC3339)
	staleCapture := now.Add(-48 * time.Hour).Format(time.RFC3339)
	obsTime := now.Add(-20 * time.Minute).Format(time.RFC3339)
	bounds := Bounds{
		MaxCaptureAge:             24 * time.Hour,
		MaxCrossTypeSkew:          2 * time.Hour,
		MaxPlatformObservationAge: 24 * time.Hour,
	}

	apps := []ApplicationObservation{
		{
			Application: Application{
				Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-0fresh",
				ResourceType: ssmEC2ResourceType, SourceType: ssmInventoryTypeApplication,
				SchemaVersion: "1.0.0", CaptureTime: freshCapture,
				Name: assessStrPtr("openssl"), Version: assessStrPtr("3.0.11"), PackageID: assessStrPtr("pkg:deb/debian/openssl@3.0.11"),
			},
			FactID: "app-fresh",
		},
		{
			Application: Application{
				Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-0fresh",
				ResourceType: ssmEC2ResourceType, SourceType: ssmInventoryTypeApplication,
				SchemaVersion: "1.0.0", CaptureTime: freshCapture,
				Name: assessStrPtr("tombstoned"), Version: assessStrPtr("1.0"),
			},
			FactID:    "app-tombstone",
			Tombstone: true,
		},
		{
			Application: Application{
				Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-0stale",
				ResourceType: ssmEC2ResourceType, SourceType: ssmInventoryTypeApplication,
				SchemaVersion: "1.0.0", CaptureTime: staleCapture,
				Name: assessStrPtr("curl"), Version: assessStrPtr("7.88.1"),
			},
			FactID: "app-stale",
		},
	}
	platforms := []PlatformObservation{
		{
			Platform: Platform{
				Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-0fresh",
				ResourceType: ssmEC2ResourceType, SourceType: ssmPlatformSourceInventory,
				PlatformType: assessStrPtr("Linux"), PlatformName: assessStrPtr("Debian"), PlatformVersion: assessStrPtr("12"),
				CaptureTime: assessStrPtr(freshCapture), ObservationTime: obsTime,
			},
			FactID: "plat-fresh",
		},
		{
			Platform: Platform{
				Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-0stale",
				ResourceType: ssmEC2ResourceType, SourceType: ssmPlatformSourceInventory,
				PlatformName: assessStrPtr("Ubuntu"), PlatformVersion: assessStrPtr("22.04"),
				CaptureTime: assessStrPtr(freshCapture), ObservationTime: obsTime,
			},
			FactID: "plat-conflict-1",
		},
		{
			Platform: Platform{
				Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-0stale",
				ResourceType: ssmEC2ResourceType, SourceType: ssmPlatformSourceInventory,
				PlatformName: assessStrPtr("Ubuntu"), PlatformVersion: assessStrPtr("24.04"),
				CaptureTime: assessStrPtr(freshCapture), ObservationTime: obsTime,
			},
			FactID: "plat-conflict-2",
		},
	}

	assessed, err := AssessHosts(apps, platforms, bounds, now)
	if err != nil {
		t.Fatalf("AssessHosts() error = %v", err)
	}
	if len(assessed) != 2 {
		t.Fatalf("len(assessed) = %d, want 2 hosts", len(assessed))
	}

	fresh := assessed[0]
	if fresh.Host.InstanceID != "i-0fresh" {
		t.Fatalf("assessed[0].Host.InstanceID = %q, want i-0fresh", fresh.Host.InstanceID)
	}
	if !fresh.AppVerdict.Complete || fresh.AppVerdict.Stale {
		t.Fatalf("fresh.AppVerdict = %+v, want Complete=true Stale=false", fresh.AppVerdict)
	}
	if len(fresh.Apps) != 1 || fresh.Skipped[skipTombstone] != 1 {
		t.Fatalf("fresh apps=%d skipped=%+v, want 1 live app and 1 tombstone", len(fresh.Apps), fresh.Skipped)
	}
	if !fresh.PairedPlatformSources[ssmPlatformSourceInventory] {
		t.Fatalf("fresh.PairedPlatformSources = %+v, want inventory paired", fresh.PairedPlatformSources)
	}

	stale := assessed[1]
	if stale.Host.InstanceID != "i-0stale" {
		t.Fatalf("assessed[1].Host.InstanceID = %q, want i-0stale", stale.Host.InstanceID)
	}
	if stale.AppVerdict.Complete || !stale.AppVerdict.Stale {
		t.Fatalf("stale.AppVerdict = %+v, want Complete=false Stale=true", stale.AppVerdict)
	}
	if len(stale.ConflictedPlatformSources) != 1 || stale.ConflictedPlatformSources[0] != ssmPlatformSourceInventory {
		t.Fatalf("stale.ConflictedPlatformSources = %#v, want [ssm_inventory]", stale.ConflictedPlatformSources)
	}
}

func TestAssessHostsRejectsInvalidBounds(t *testing.T) {
	t.Parallel()

	if _, err := AssessHosts(nil, nil, Bounds{}, time.Now()); err == nil {
		t.Fatal("AssessHosts() with zero Bounds returned nil, want error")
	}
}

func assessStrPtr(value string) *string { return &value }
