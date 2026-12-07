// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
)

type stubBackendOwnershipResolver struct {
	answers map[string]struct {
		repoID     string
		backendUID string
		outcome    canonical.TerraformStateOwnershipOutcome
	}
}

func (s *stubBackendOwnershipResolver) ResolveOwningRepoID(
	_ context.Context, backendKind, locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func (s *stubBackendOwnershipResolver) ResolveOwningBackend(
	_ context.Context, backendKind, locatorHash string,
) (string, string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.backendUID, ans.outcome
}

func TestTerraformStateTracksStateEdgeStatements(t *testing.T) {
	t.Parallel()

	resolver := &stubBackendOwnershipResolver{
		answers: map[string]struct {
			repoID     string
			backendUID string
			outcome    canonical.TerraformStateOwnershipOutcome
		}{
			"s3:hash-resolved": {
				repoID:     "repo-mono",
				backendUID: "backend-uid-prod",
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
			"s3:hash-dup-backend": {
				repoID:     "repo-mono",
				backendUID: "", // fail closed on ambiguous duplicate backend blocks
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
			"s3:hash-unowned": {
				outcome: canonical.TerraformStateOwnershipNoOwner,
			},
		},
	}

	writer := NewCanonicalNodeWriter(&recordingExecutor{}, 500, nil).
		WithTerraformStateOwnershipResolver(resolver)

	rows := writer.resolveTerraformStateOwnership(context.Background(), []canonical.TerraformStateResourceRow{
		{UID: "uid-root", BackendKind: "s3", ScopeLocatorHash: "hash-resolved"},
		{UID: "uid-ext-reg", BackendKind: "s3", ScopeLocatorHash: "hash-resolved", ConfigMatchNoCandidate: true},
		{UID: "uid-dup-backend", BackendKind: "s3", ScopeLocatorHash: "hash-dup-backend"},
		{UID: "uid-unowned", BackendKind: "s3", ScopeLocatorHash: "hash-unowned"},
		{UID: "uid-transient", BackendKind: "s3", ScopeLocatorHash: ""},
	})

	stmts := writer.terraformStateTracksStateEdgeStatements(canonical.CanonicalMaterialization{
		ScopeID:                 "state_snapshot:s3:hash-resolved",
		GenerationID:            "gen-1",
		TerraformStateResources: rows,
	})
	if len(stmts) != 1 {
		t.Fatalf("TRACKS_STATE statement count = %d, want 1", len(stmts))
	}
	stmt := stmts[0]
	if !strings.Contains(stmt.Cypher, "MATCH (b:TerraformBackend {uid: row.backend_uid})") ||
		!strings.Contains(stmt.Cypher, "MERGE (b)-[e:TRACKS_STATE]->(s)") {
		t.Fatalf("unexpected TRACKS_STATE write Cypher: %s", stmt.Cypher)
	}
	emitted := stmt.Parameters["rows"].([]map[string]any)
	if len(emitted) != 2 {
		t.Fatalf("TRACKS_STATE rows = %d, want 2 (root + external registry resource)", len(emitted))
	}
	for _, r := range emitted {
		if r["backend_uid"] != "backend-uid-prod" {
			t.Fatalf("backend_uid = %#v, want backend-uid-prod", r["backend_uid"])
		}
		if r["scope_id"] != "state_snapshot:s3:hash-resolved" || r["generation_id"] != "gen-1" {
			t.Fatalf("unexpected row metadata: %#v", r)
		}
	}
}

func TestTerraformStateTracksStateEdgeRetractStatements(t *testing.T) {
	t.Parallel()

	writer := NewCanonicalNodeWriter(&recordingExecutor{}, 500, nil)

	firstGen := canonical.CanonicalMaterialization{
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{
			{UID: "uid-1", OwnershipOutcome: canonical.TerraformStateOwnershipResolved},
		},
	}
	if stmts := writer.terraformStateTracksStateEdgeRetractStatements(firstGen); len(stmts) != 0 {
		t.Fatalf("FirstGeneration TRACKS_STATE retract statements = %d, want 0", len(stmts))
	}

	deltaMat := canonical.CanonicalMaterialization{
		ScopeID:         "scope-1",
		GenerationID:    "gen-2",
		FirstGeneration: false,
		DeltaProjection: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{
			{UID: "uid-resolved", OwnershipOutcome: canonical.TerraformStateOwnershipResolved},
			{UID: "uid-no-owner", OwnershipOutcome: canonical.TerraformStateOwnershipNoOwner},
			{UID: "uid-ambig-owner", OwnershipOutcome: canonical.TerraformStateOwnershipAmbiguousOwner},
			{UID: "uid-transient", OwnershipOutcome: canonical.TerraformStateOwnershipTransientFailure},
		},
	}
	stmts := writer.terraformStateTracksStateEdgeRetractStatements(deltaMat)
	if len(stmts) != 1 {
		t.Fatalf("DeltaProjection TRACKS_STATE retract statements = %d, want 1", len(stmts))
	}
	stmt := stmts[0]
	if !stmt.Drain || stmt.DrainVar != "" {
		t.Fatalf("retract flags = (Drain=%v, DrainVar=%q), want (true, \"\")", stmt.Drain, stmt.DrainVar)
	}
	parts := terraformstate.TerraformStateTracksStateEdgeRetractParts(deltaMat, 500)
	if len(parts) != 1 || !parts[0].IsRetract {
		t.Fatalf("retract parts = %#v, want 1 IsRetract part", parts)
	}
	if strings.Contains(stmt.Cypher, "COUNT {") || strings.Contains(stmt.Cypher, "DETACH DELETE") {
		t.Fatalf("forbidden Cypher construct in TRACKS_STATE retract: %s", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MATCH (s:TerraformStateResource)\nWHERE s.uid IN $uids\nCALL {") {
		t.Fatalf("TRACKS_STATE retract must anchor uid index seek before CALL subquery:\n%s", stmt.Cypher)
	}
	uids := stmt.Parameters["uids"].([]string)
	if len(uids) != 3 {
		t.Fatalf("retract uids = %v, want 3 (excluding transient failure)", uids)
	}
}
