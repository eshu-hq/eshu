// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

type recordedKustomizeFixture struct {
	SourceFile   string         `json:"source_file"`
	SourceSHA256 string         `json:"source_sha256"`
	Payload      map[string]any `json:"payload"`
}

// TestKustomizeDeployableOverlayB7FixtureExtendsBase guards the B-7 corpus
// fixture tests/fixtures/ecosystems/kustomize-deployable-overlay against
// drift for the #5445 EXTENDS_BASE edge. It loads satellite-recorded YAML
// parser outputs for the fixture's root kustomization.yaml and
// base/kustomization.yaml (verifying sha256 against the committed fixture
// sources so any source drift fails), then proves
// kustomizeExtendsBaseEdgeStatements resolves the overlay -> base edge.
//
// The base is modeled as already-persisted (returned by the resolver, not in
// mat.Entities), the representative delta shape: only the overlay file
// changed this cycle, and the base's own uid/base_refs must still resolve
// correctly from a prior-cycle read, matching KustomizeOverlayResolver's own
// documented reason for existing.
func TestKustomizeDeployableOverlayB7FixtureExtendsBase(t *testing.T) {
	t.Parallel()

	fixtureRoot := filepath.Join("..", "..", "..", "..", "..", "..", "tests", "fixtures", "ecosystems", "kustomize-deployable-overlay")

	overlayRow := loadRecordedKustomizeOverlayFixtureRow(
		t,
		filepath.Join(fixtureRoot, "kustomization.yaml"),
		filepath.Join("..", "..", "testdata", "kustomize_deployable_overlay_root.recorded.json"),
	)
	baseRow := loadRecordedKustomizeOverlayFixtureRow(
		t,
		filepath.Join(fixtureRoot, "base", "kustomization.yaml"),
		filepath.Join("..", "..", "testdata", "kustomize_deployable_overlay_base.recorded.json"),
	)

	rawBaseRefs, ok := overlayRow["bases"].([]any)
	if !ok {
		t.Fatalf("fixture kustomization.yaml bases = %#v (wrong type), want a list containing \"./base\"", overlayRow["bases"])
	}
	var hasLocalBase bool
	for _, entry := range rawBaseRefs {
		if ref, _ := entry.(string); ref == "./base" {
			hasLocalBase = true
		}
	}
	if !hasLocalBase {
		t.Fatalf("fixture kustomization.yaml bases = %#v, want a row containing \"./base\" -- fixture drifted from the #5445 slice-3 EXTENDS_BASE proof", rawBaseRefs)
	}

	w := &CanonicalNodeWriter{
		kustomizeOverlayResolver: &fakeKustomizeOverlayResolver{
			rows: map[string][]node.KustomizeOverlayRow{
				"kustomize-deployable-overlay": {
					{UID: "uid-base", Path: "base/kustomization.yaml"},
				},
			},
		},
	}
	mat := canonical.CanonicalMaterialization{
		RepoID:       "kustomize-deployable-overlay",
		GenerationID: "gen-fixture",
		Entities: []canonical.EntityRow{
			{
				Label:    "KustomizeOverlay",
				EntityID: "uid-overlay",
				FilePath: "kustomization.yaml",
				Metadata: overlayRow,
			},
		},
	}

	stmts := w.kustomizeExtendsBaseEdgeStatements(context.Background(), mat)

	var found bool
	for _, stmt := range stmts {
		if stmt.Operation != sourcecypher.OperationCanonicalUpsert {
			continue
		}
		rows, ok := stmt.Parameters["rows"].([]map[string]any)
		if !ok {
			continue
		}
		for _, row := range rows {
			if row["source_uid"] == "uid-overlay" && row["target_uid"] == "uid-base" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("fixture did not resolve an EXTENDS_BASE uid-overlay -> uid-base edge; statements=%+v", stmts)
	}

	_ = baseRow // verified against recorded satellite output and source sha256 above
}

// loadRecordedKustomizeOverlayFixtureRow verifies the live source file's
// sha256 against the satellite-recorded fixture JSON and returns the single
// kustomize_overlays row it contains.
func loadRecordedKustomizeOverlayFixtureRow(t *testing.T, sourcePath, recordedPath string) map[string]any {
	t.Helper()
	sourceBytes, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read source fixture %s: %v", sourcePath, err)
	}
	raw, err := os.ReadFile(recordedPath)
	if err != nil {
		t.Fatalf("read recorded fixture %s: %v", recordedPath, err)
	}
	var fixture recordedKustomizeFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal %s: %v", recordedPath, err)
	}
	sum := sha256.Sum256(sourceBytes)
	if got := hex.EncodeToString(sum[:]); got != fixture.SourceSHA256 {
		t.Fatalf("%s sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite record -file", sourcePath, got, fixture.SourceSHA256)
	}
	overlays, ok := fixture.Payload["kustomize_overlays"].([]any)
	if !ok || len(overlays) != 1 {
		t.Fatalf("%s kustomize_overlays = %#v, want exactly one row", recordedPath, fixture.Payload["kustomize_overlays"])
	}
	row, ok := overlays[0].(map[string]any)
	if !ok {
		t.Fatalf("%s kustomize_overlays[0] = %T, want map[string]any", recordedPath, overlays[0])
	}
	return row
}
