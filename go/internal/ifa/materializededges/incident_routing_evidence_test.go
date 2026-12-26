// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/ifa"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
)

// TestIncidentRoutingEvidenceFamilyReproducesExpectedEdges is the
// incident_routing_evidence vacuity guard's own proof: the production
// builder over the Odù's facts plus production-parser-derived Declared,
// projected through ExtractIncidentRoutingEvidenceRows and mapped slot to
// relationship type through the writer's own registry, reproduces the
// hand-derived 3-edge set exactly — across all three registry types, with
// the tombstoned applied fact contributing no edge.
func TestIncidentRoutingEvidenceFamilyReproducesExpectedEdges(t *testing.T) {
	t.Parallel()

	odu := ifa.IncidentRoutingEvidenceFamilyOdu().Odu
	ok, detail := resolveIncidentRoutingEvidenceMaterializedEdges(
		odu,
		incidentRoutingEvidenceExpectedEdgesPath(repoRootDir(t)),
	)
	if !ok {
		t.Fatalf("incident_routing_evidence guard reported uncovered: %s", detail)
	}
	t.Logf("covered: %s", detail)
}

// TestIncidentRoutingEvidenceEnvelopeMirrorsParserOutput pins the Odù's
// hand-built declaration envelope to the production parser+decode seam the
// guard uses: the envelope's entity identity, start line, and metadata must
// decode (through DecodeIncidentRoutingDeclaredEvidence) to exactly the
// Declared row the guard derives from pagerduty.tf. A fixture or parser
// change that moves entity_name, start line, or any decoded metadata key
// fails here in `go test` instead of only in the live matrix.
func TestIncidentRoutingEvidenceEnvelopeMirrorsParserOutput(t *testing.T) {
	t.Parallel()

	expectedEdgesPath := incidentRoutingEvidenceExpectedEdgesPath(repoRootDir(t))
	declared, problem := incidentRoutingEvidenceDeclaredFromTerraformFixture(expectedEdgesPath)
	if problem != "" {
		t.Fatalf("fixture decode failed: %s", problem)
	}
	if len(declared) != 1 {
		t.Fatalf("declared rows = %d, want 1", len(declared))
	}

	odu := ifa.IncidentRoutingEvidenceFamilyOdu().Odu
	var envelopes []map[string]any
	for _, fact := range odu.Facts {
		if kind, _ := fact.Payload["graph_kind"].(string); kind == "content_entity" {
			envelopes = append(envelopes, fact.Payload)
		}
	}
	if len(envelopes) != 1 {
		for i, env := range envelopes {
			name, _ := env["entity_name"].(string)
			line, _ := env["start_line"].(int)
			t.Logf("content_entity envelope %d: entity_name=%q start_line=%d", i, name, line)
		}
		t.Fatalf("odù carries %d content_entity envelopes, want 1", len(envelopes))
	}
	envelope := envelopes[0]
	entityName, _ := envelope["entity_name"].(string)
	startLine, _ := envelope["start_line"].(int)
	metadata, _ := envelope["entity_metadata"].(map[string]any)
	// start_line may decode as int64/float64 through a JSON round trip.
	if startLine == 0 {
		switch line := envelope["start_line"].(type) {
		case int64:
			startLine = int(line)
		case float64:
			startLine = int(line)
		}
	}
	entityID, _ := envelope["entity_id"].(string)
	repoID, _ := envelope["repo_id"].(string)
	relativePath, _ := envelope["relative_path"].(string)
	reddecoded := incident.DecodeIncidentRoutingDeclaredEvidence(
		entityID, repoID, relativePath, entityName, startLine, metadata,
	)
	if reddecoded != declared[0] {
		t.Fatalf("envelope decodes to %+v, want parser output %+v", reddecoded, declared[0])
	}
}

// TestIncidentRoutingEvidenceGuardRedsWithoutDeclared pins the RED half of
// the guard's contract: the Odù's facts alone, with no Declared evidence,
// project zero rows, so a fixture that lost its Terraform-source declaration
// can never reproduce the 3-edge set. This is the failing state the
// Terraform-fixture derivation in the guard exists to close.
func TestIncidentRoutingEvidenceGuardRedsWithoutDeclared(t *testing.T) {
	t.Parallel()

	odu := ifa.IncidentRoutingEvidenceFamilyOdu().Odu
	inputs, quarantined, err := incident.BuildIncidentRoutingEvidenceInputs(
		incident.IncidentRoutingRawEvidence{Facts: odu.Facts},
	)
	if err != nil {
		t.Fatalf("BuildIncidentRoutingEvidenceInputs() error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %d, want 0 on the all-valid fixture", len(quarantined))
	}
	var rows []map[string]any
	for _, input := range inputs {
		inputRows, _ := incident.ExtractIncidentRoutingEvidenceRows(input)
		rows = append(rows, inputRows...)
	}
	if len(rows) != 0 {
		t.Fatalf("rows without Declared = %d, want 0: %#v", len(rows), rows)
	}
}

// TestIncidentRoutingEvidenceFixtureFailsClosedOnDigestMismatch proves P5.1
// on the recorded lockstep fixture seam: copying pagerduty.tf, its sibling
// pagerduty.recorded.json, and expected-edges to an isolated directory passes;
// mutating pagerduty.tf by 1 byte fails closed with a digest mismatch and
// regeneration command; restoring pagerduty.tf passes again.
func TestIncidentRoutingEvidenceFixtureFailsClosedOnDigestMismatch(t *testing.T) {
	t.Parallel()

	srcDir := filepath.Dir(incidentRoutingEvidenceExpectedEdgesPath(repoRootDir(t)))
	tmpDir := t.TempDir()
	for _, name := range []string{
		filepath.Base(incidentRoutingEvidenceExpectedEdgesRelPath),
		incidentRoutingEvidenceTerraformFixtureName,
		"pagerduty.recorded.json",
	} {
		raw, err := os.ReadFile(filepath.Join(srcDir, name)) // #nosec G304 -- repo fixture files.
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, name), raw, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	tmpExpectedPath := filepath.Join(tmpDir, filepath.Base(incidentRoutingEvidenceExpectedEdgesRelPath))
	tfPath := filepath.Join(tmpDir, incidentRoutingEvidenceTerraformFixtureName)

	originalTF, err := os.ReadFile(tfPath) // #nosec G304 -- temp test fixture.
	if err != nil {
		t.Fatalf("read temp pagerduty.tf: %v", err)
	}

	declared, problem := incidentRoutingEvidenceDeclaredFromTerraformFixture(tmpExpectedPath)
	if problem != "" {
		t.Fatalf("unmodified recorded fixture failed: %s", problem)
	}
	if len(declared) != 1 {
		t.Fatalf("unmodified declared rows = %d, want 1", len(declared))
	}

	// Mutate pagerduty.tf by 1 byte without regenerating pagerduty.recorded.json.
	mutatedTF := append(append([]byte(nil), originalTF...), '\n')
	if err := os.WriteFile(tfPath, mutatedTF, 0o600); err != nil {
		t.Fatalf("write mutated pagerduty.tf: %v", err)
	}
	if _, problem := incidentRoutingEvidenceDeclaredFromTerraformFixture(tmpExpectedPath); problem == "" {
		t.Fatal("mutated pagerduty.tf passed without digest mismatch; recorded fixture must fail closed")
	} else {
		if !strings.Contains(problem, "sha256") && !strings.Contains(problem, "digest") {
			t.Fatalf("mutated fixture failure %q does not report digest mismatch", problem)
		}
		if !strings.Contains(problem, "eshu-collector-git-satellite record -file") {
			t.Fatalf("mutated fixture failure %q does not include regeneration hint", problem)
		}
	}

	// Restore pagerduty.tf and verify it returns to green.
	if err := os.WriteFile(tfPath, originalTF, 0o600); err != nil {
		t.Fatalf("restore pagerduty.tf: %v", err)
	}
	restored, problem := incidentRoutingEvidenceDeclaredFromTerraformFixture(tmpExpectedPath)
	if problem != "" {
		t.Fatalf("restored fixture failed: %s", problem)
	}
	if len(restored) != 1 || restored[0] != declared[0] {
		t.Fatalf("restored declared = %+v, want %+v", restored, declared)
	}
}
