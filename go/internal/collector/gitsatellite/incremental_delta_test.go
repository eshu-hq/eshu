// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestVersionInfoHasCapability(t *testing.T) {
	t.Parallel()

	legacy := VersionInfo{Version: "0.1.0"}
	if legacy.HasCapability(CapabilityIncrementalDelta) {
		t.Fatal("legacy VersionInfo without capabilities reported incremental_delta=true")
	}
	if legacy.HasCapability("") {
		t.Fatal("empty capability should return false")
	}

	capable := VersionInfo{
		Version:      "0.2.0",
		Capabilities: []string{"other", " " + CapabilityIncrementalDelta + " "},
	}
	if !capable.HasCapability(CapabilityIncrementalDelta) {
		t.Fatal("capable VersionInfo reported incremental_delta=false, want true")
	}
	if capable.HasCapability("nonexistent") {
		t.Fatal("capable VersionInfo reported nonexistent=true, want false")
	}

	var legacyLog bytes.Buffer
	okClient := Client{
		BinaryPath: buildStubSatellite(t, "ok"),
		Logger:     slog.New(slog.NewTextHandler(&legacyLog, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	legacyInfo, err := okClient.VerifyReadiness(context.Background())
	if err != nil {
		t.Fatalf("VerifyReadiness(ok) error = %v", err)
	}
	if legacyInfo.HasCapability(CapabilityIncrementalDelta) {
		t.Fatalf("legacy stub advertised %q unexpectedly: %+v", CapabilityIncrementalDelta, legacyInfo.Capabilities)
	}
	if !strings.Contains(legacyLog.String(), "incremental_delta_capable=false") {
		t.Fatalf("legacy readiness log missing incremental_delta_capable=false: %s", legacyLog.String())
	}

	var incLog bytes.Buffer
	incClient := Client{
		BinaryPath: buildStubSatellite(t, "incremental-capable"),
		Logger:     slog.New(slog.NewTextHandler(&incLog, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	incInfo, err := incClient.VerifyReadiness(context.Background())
	if err != nil {
		t.Fatalf("VerifyReadiness(incremental-capable) error = %v", err)
	}
	if !incInfo.HasCapability(CapabilityIncrementalDelta) {
		t.Fatalf("incremental-capable stub missing %q: %+v", CapabilityIncrementalDelta, incInfo.Capabilities)
	}
	if !strings.Contains(incLog.String(), "incremental_delta_capable=true") || !strings.Contains(incLog.String(), CapabilityIncrementalDelta) {
		t.Fatalf("capable readiness log missing capability fields: %s", incLog.String())
	}
}

func TestBuildSDKRequestSerializesIncrementalFieldsOnlyWhenSet(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	contract := DefaultContract()

	legacyReq := sampleRequest()
	legacySDK, err := buildSDKRequest(context.Background(), legacyReq, contract, now)
	if err != nil {
		t.Fatalf("buildSDKRequest(legacy) error = %v", err)
	}
	if _, exists := legacySDK.Config["delta_incremental"]; exists {
		t.Fatalf("legacy request unexpectedly included delta_incremental: %#v", legacySDK.Config)
	}
	if _, exists := legacySDK.Config["repos_dir"]; exists {
		t.Fatalf("legacy request unexpectedly included repos_dir: %#v", legacySDK.Config)
	}

	// Verify whitespace-only ReposDir is also omitted.
	blankReposReq := sampleRequest()
	blankReposReq.ReposDir = "   "
	blankReposSDK, err := buildSDKRequest(context.Background(), blankReposReq, contract, now)
	if err != nil {
		t.Fatalf("buildSDKRequest(blank repos_dir) error = %v", err)
	}
	legacyBytes, err := json.Marshal(legacySDK)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	blankBytes, err := json.Marshal(blankReposSDK)
	if err != nil {
		t.Fatalf("marshal blank repos_dir: %v", err)
	}
	if string(legacyBytes) != string(blankBytes) {
		t.Fatalf("stdin JSON drifted when incremental fields unset:\nlegacy=%s\nblank=%s", legacyBytes, blankBytes)
	}

	incReq := sampleRequest()
	incReq.DeltaIncremental = true
	incReq.ReposDir = "/data/repos"
	incSDK, err := buildSDKRequest(context.Background(), incReq, contract, now)
	if err != nil {
		t.Fatalf("buildSDKRequest(incremental) error = %v", err)
	}
	if got, _ := incSDK.Config["delta_incremental"].(bool); !got {
		t.Fatalf("delta_incremental = %#v, want true", incSDK.Config["delta_incremental"])
	}
	if got, _ := incSDK.Config["repos_dir"].(string); got != "/data/repos" {
		t.Fatalf("repos_dir = %#v, want /data/repos", incSDK.Config["repos_dir"])
	}
}

func TestStreamRepositoryEnforcesDeltaIncrementalFailClosed(t *testing.T) {
	t.Parallel()

	t.Run("accepts_incremental_delta_with_flag_and_repos_dir", func(t *testing.T) {
		t.Parallel()
		req := sampleRequest()
		req.DeltaIncremental = true
		req.ReposDir = "/data/repos"
		client := Client{BinaryPath: buildStubSatellite(t, "incremental-ok")}
		gen, err := client.StreamRepository(context.Background(), req)
		if err != nil {
			t.Fatalf("StreamRepository(incremental-ok) error = %v", err)
		}
		var envs []facts.Envelope
		for env := range gen.Facts {
			envs = append(envs, env)
		}
		if err := gen.FactStreamErr(); err != nil {
			t.Fatalf("FactStreamErr() = %v, want nil", err)
		}
		if len(envs) != 1 {
			t.Fatalf("fact count = %d, want 1", len(envs))
		}
		if saw, _ := envs[0].Payload["saw_delta_incremental"].(bool); !saw {
			t.Fatalf("satellite did not receive delta_incremental=true: %#v", envs[0].Payload)
		}
		if sawDir, _ := envs[0].Payload["saw_repos_dir"].(string); sawDir != req.ReposDir {
			t.Fatalf("satellite repos_dir = %q, want %q", sawDir, req.ReposDir)
		}
	})

	t.Run("aborts_when_repository_fact_omits_delta_incremental", func(t *testing.T) {
		t.Parallel()
		req := sampleRequest()
		req.DeltaIncremental = true
		client := Client{BinaryPath: buildStubSatellite(t, "incremental-missing-flag")}
		gen, err := client.StreamRepository(context.Background(), req)
		if err == nil {
			for range gen.Facts {
			}
			err = gen.FactStreamErr()
		}
		if !errors.Is(err, ErrMissingDeltaIncremental) {
			t.Fatalf("error = %v, want errors.Is(_, ErrMissingDeltaIncremental)", err)
		}
	})

	t.Run("aborts_when_repository_fact_sets_delta_incremental_false", func(t *testing.T) {
		t.Parallel()
		req := sampleRequest()
		req.DeltaIncremental = true
		client := Client{BinaryPath: buildStubSatellite(t, "incremental-false-flag")}
		gen, err := client.StreamRepository(context.Background(), req)
		if err == nil {
			for range gen.Facts {
			}
			err = gen.FactStreamErr()
		}
		if !errors.Is(err, ErrMissingDeltaIncremental) {
			t.Fatalf("error = %v, want errors.Is(_, ErrMissingDeltaIncremental)", err)
		}
	})

	t.Run("aborts_mid_stream_when_bad_repository_fact_follows_file_fact", func(t *testing.T) {
		t.Parallel()
		req := sampleRequest()
		req.DeltaIncremental = true
		client := Client{BinaryPath: buildStubSatellite(t, "incremental-missing-after-file")}
		gen, err := client.StreamRepository(context.Background(), req)
		if err == nil {
			for range gen.Facts {
			}
			err = gen.FactStreamErr()
		}
		if !errors.Is(err, ErrMissingDeltaIncremental) {
			t.Fatalf("mid-stream error = %v, want errors.Is(_, ErrMissingDeltaIncremental)", err)
		}
	})

	t.Run("allows_full_snapshot_fallback_when_delta_incremental_requested", func(t *testing.T) {
		t.Parallel()
		req := sampleRequest()
		req.DeltaIncremental = true
		client := Client{BinaryPath: buildStubSatellite(t, "incremental-full-fallback")}
		gen, err := client.StreamRepository(context.Background(), req)
		if err != nil {
			t.Fatalf("StreamRepository(incremental-full-fallback) error = %v", err)
		}
		for range gen.Facts {
		}
		if err := gen.FactStreamErr(); err != nil {
			t.Fatalf("FactStreamErr() = %v, want nil", err)
		}
	})

	t.Run("allows_legacy_cumulative_delta_without_delta_incremental_flag", func(t *testing.T) {
		t.Parallel()
		req := sampleRequest()
		req.DeltaIncremental = false
		client := Client{BinaryPath: buildStubSatellite(t, "incremental-missing-flag")}
		gen, err := client.StreamRepository(context.Background(), req)
		if err != nil {
			t.Fatalf("StreamRepository(legacy cumulative) error = %v", err)
		}
		for range gen.Facts {
		}
		if err := gen.FactStreamErr(); err != nil {
			t.Fatalf("FactStreamErr() = %v, want nil", err)
		}
	})
}
