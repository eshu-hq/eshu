// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/githost/preparse"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestLoadSnapshotSCIPArtifactPathsAndTriStateGoTypesFromEnv(t *testing.T) {
	t.Parallel()

	cfg := LoadSnapshotSCIPConfig(func(key string) string {
		if key == "ESHU_SCIP_ARTIFACT_PATHS" {
			return " /ci/a.scip , /ci/b.scip "
		}
		return ""
	})
	want := []string{"/ci/a.scip", "/ci/b.scip"}
	if !reflect.DeepEqual(cfg.ArtifactPaths, want) {
		t.Fatalf("ArtifactPaths = %#v, want %#v", cfg.ArtifactPaths, want)
	}

	if got := LoadGoTypesEnabledFromEnv(func(string) string { return "" }); got != nil {
		t.Fatalf("blank ESHU_GO_TYPES_ENABLED = %v, want nil", *got)
	}
	if got := LoadGoTypesEnabledFromEnv(func(string) string { return "false" }); got == nil || *got {
		t.Fatalf("false ESHU_GO_TYPES_ENABLED = %v, want *false", got)
	}
	if got := LoadGoTypesEnabledFromEnv(func(string) string { return "true" }); got == nil || !*got {
		t.Fatalf("true ESHU_GO_TYPES_ENABLED = %v, want *true", got)
	}
}

func TestPreparseConfigForFoldsSCIPArtifactDigestsAndGoTypesDisabled(t *testing.T) {
	t.Parallel()

	syncCfg := RepoSyncConfig{}
	base := preparse.ConfigDigest(PreparseConfigFor(SatelliteOptions{}, syncCfg, nil, nil))

	disabled := false
	disabledDigest := preparse.ConfigDigest(PreparseConfigFor(SatelliteOptions{GoTypesEnabled: &disabled}, syncCfg, nil, nil))
	if disabledDigest == base {
		t.Fatalf("GoTypesEnabled=false did not change ConfigDigest (%q)", base)
	}

	enabled := true
	enabledDigest := preparse.ConfigDigest(PreparseConfigFor(SatelliteOptions{GoTypesEnabled: &enabled}, syncCfg, nil, nil))
	if enabledDigest != base {
		t.Fatalf("GoTypesEnabled=true digest %q != nil default digest %q", enabledDigest, base)
	}

	readV1 := func(p string) ([]byte, error) {
		if p == "/ci/index.scip" {
			return []byte("v1"), nil
		}
		return nil, errors.New("missing")
	}
	readV2 := func(p string) ([]byte, error) {
		if p == "/ci/index.scip" {
			return []byte("v2"), nil
		}
		return nil, errors.New("missing")
	}
	optsWithSCIP := SatelliteOptions{SCIP: SnapshotSCIPConfig{ArtifactPaths: []string{"/ci/index.scip"}}}
	d1 := preparse.ConfigDigest(PreparseConfigFor(optsWithSCIP, syncCfg, nil, readV1))
	d2 := preparse.ConfigDigest(PreparseConfigFor(optsWithSCIP, syncCfg, nil, readV2))
	if d1 == base {
		t.Fatalf("SCIPArtifactPaths did not change ConfigDigest (%q)", base)
	}
	if d1 == d2 {
		t.Fatalf("in-place SCIP artifact content update did not change ConfigDigest (%q)", d1)
	}
}

func TestBuildSatelliteRequestForwardsSCIPArtifactPathsAndGoTypesEnabled(t *testing.T) {
	t.Parallel()

	disabled := false
	src := &GitSource{
		SnapshotOptions: SatelliteOptions{
			SCIP: SnapshotSCIPConfig{
				ArtifactPaths: []string{"/ci/index.scip"},
			},
			GoTypesEnabled: &disabled,
		},
	}
	req := src.buildSatelliteRequest(
		SelectedRepository{RepoPath: "/repo"},
		scope.IngestionScope{ScopeID: "scope-1"},
		scope.ScopeGeneration{GenerationID: "gen-1"},
		"run-1",
		time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC),
		"inst-1",
	)
	if !reflect.DeepEqual(req.SCIPArtifactPaths, []string{"/ci/index.scip"}) {
		t.Fatalf("SCIPArtifactPaths = %#v, want [/ci/index.scip]", req.SCIPArtifactPaths)
	}
	if req.GoTypesEnabled == nil || *req.GoTypesEnabled {
		t.Fatalf("GoTypesEnabled = %v, want *false", req.GoTypesEnabled)
	}
}
