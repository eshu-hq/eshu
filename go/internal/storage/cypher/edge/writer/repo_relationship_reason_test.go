// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

const staleRuntimeServicesRepoReason = "Runtime services list declares repository dependency"

func TestCrossRepoArgoCDDeploysFromPreservesEvidenceReasonEndToEnd(t *testing.T) {
	t.Parallel()

	const argocdRationale = "ArgoCD Application source references the target repository"
	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindArgoCDAppSource,
			RelationshipType: relationships.RelDeploysFrom,
			SourceRepoID:     "repo-argocd-apps",
			TargetRepoID:     "repo-payments",
			Confidence:       0.98,
			Rationale:        argocdRationale,
		},
	}

	intentWriter := &recordingIntentWriter{}
	handler := crossrepo.CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeCrossRepoEvidenceLoader{facts: evidence},
		IntentWriter:   intentWriter,
	}
	if _, err := handler.Resolve(context.Background(), "scope-1", "gen-1"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(intentWriter.rows) != 1 || len(intentWriter.rows[0]) != 1 {
		t.Fatalf("unexpected intent batches: %d", len(intentWriter.rows))
	}

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)
	if _, err := writer.WriteEdges(
		context.Background(),
		reducercontract.DomainRepoDependency,
		intentWriter.rows[0],
		"resolver/cross-repo",
	); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}

	if checked := assertUnwindRowsCarryReferencedKeys(t, executor.calls); checked < 1 {
		t.Fatalf("checked %d rows, want at least 1", checked)
	}

	found := false
	for _, call := range executor.calls {
		if !strings.Contains(call.Cypher, "MERGE (source_repo)-[rel:DEPLOYS_FROM]->(target_repo)") {
			continue
		}
		found = true
		if strings.Contains(call.Cypher, staleRuntimeServicesRepoReason) {
			t.Fatalf("DEPLOYS_FROM Cypher hardcodes misleading reason %q", staleRuntimeServicesRepoReason)
		}
		if !strings.Contains(call.Cypher, "rel.reason = row.reason") {
			t.Fatalf("DEPLOYS_FROM Cypher does not bind rel.reason = row.reason:\n%s", call.Cypher)
		}
		rowsOut := call.Parameters["rows"].([]map[string]any)
		gotReason, _ := rowsOut[0]["reason"].(string)
		if gotReason != argocdRationale {
			t.Fatalf("row[reason] = %q, want %q", gotReason, argocdRationale)
		}
		gotRationale, _ := rowsOut[0]["rationale"].(string)
		if gotRationale != argocdRationale {
			t.Fatalf("row[rationale] = %q, want %q", gotRationale, argocdRationale)
		}
	}
	if !found {
		t.Fatal("DEPLOYS_FROM edge write statement was not emitted")
	}
}

func TestEdgeWriterRepoRelationshipReasonPrecedenceAndFallbacks(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		payload      map[string]any
		wantRelMatch string
		wantReason   string
	}{
		{
			name: "positive explicit reason takes precedence over rationale and evidence_type",
			payload: map[string]any{
				"repo_id":           "repo-a",
				"target_repo_id":    "repo-b",
				"relationship_type": "USES_MODULE",
				"reason":            "Terraform module block references shared VPC module",
				"rationale":         "fallback rationale",
				"evidence_type":     "terraform_module_source",
			},
			wantRelMatch: "MERGE (source_repo)-[rel:USES_MODULE]->(target_repo)",
			wantReason:   "Terraform module block references shared VPC module",
		},
		{
			name: "positive rationale used when reason omitted",
			payload: map[string]any{
				"repo_id":           "repo-a",
				"target_repo_id":    "repo-b",
				"relationship_type": "DEPENDS_ON",
				"rationale":         "Consumer repository imports 3 external package(s) owned by target repository",
				"evidence_type":     "code_imports",
			},
			wantRelMatch: "MERGE (source_repo)-[rel:DEPENDS_ON]->(target_repo)",
			wantReason:   "Consumer repository imports 3 external package(s) owned by target repository",
		},
		{
			name: "positive evidence_type used when reason and rationale blank",
			payload: map[string]any{
				"repo_id":           "repo-a",
				"target_repo_id":    "repo-b",
				"relationship_type": "PROVISIONS_DEPENDENCY_FOR",
				"reason":            "   ",
				"rationale":         "",
				"evidence_type":     "terraform_app_repo",
			},
			wantRelMatch: "MERGE (source_repo)-[rel:PROVISIONS_DEPENDENCY_FOR]->(target_repo)",
			wantReason:   "terraform_app_repo",
		},
		{
			name: "ambiguous empty deploys_from uses neutral wording",
			payload: map[string]any{
				"repo_id":           "repo-a",
				"target_repo_id":    "repo-b",
				"relationship_type": "DEPLOYS_FROM",
			},
			wantRelMatch: "MERGE (source_repo)-[rel:DEPLOYS_FROM]->(target_repo)",
			wantReason:   "Repository deploys from target repository",
		},
		{
			name: "ambiguous empty discovers_config_in uses neutral wording",
			payload: map[string]any{
				"repo_id":           "repo-a",
				"target_repo_id":    "repo-b",
				"relationship_type": "DISCOVERS_CONFIG_IN",
			},
			wantRelMatch: "MERGE (source_repo)-[rel:DISCOVERS_CONFIG_IN]->(target_repo)",
			wantReason:   "Repository discovers configuration in target repository",
		},
		{
			name: "ambiguous empty reads_config_from uses neutral wording",
			payload: map[string]any{
				"repo_id":           "repo-a",
				"target_repo_id":    "repo-b",
				"relationship_type": "READS_CONFIG_FROM",
			},
			wantRelMatch: "MERGE (source_repo)-[rel:READS_CONFIG_FROM]->(target_repo)",
			wantReason:   "Repository reads configuration from target repository",
		},
		{
			name: "ambiguous empty depends_on uses neutral wording",
			payload: map[string]any{
				"repo_id":        "repo-a",
				"target_repo_id": "repo-b",
			},
			wantRelMatch: "MERGE (source_repo)-[rel:DEPENDS_ON]->(target_repo)",
			wantReason:   "Repository depends on target repository",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			executor := &recordingExecutor{}
			writer := NewEdgeWriter(executor, 0)

			rows := []sharedintent.Row{{
				IntentID:     "intent-" + tc.name,
				RepositoryID: "repo-a",
				GenerationID: "gen-1",
				Payload:      tc.payload,
			}}
			if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "resolver/cross-repo"); err != nil {
				t.Fatalf("WriteEdges() error = %v", err)
			}
			if checked := assertUnwindRowsCarryReferencedKeys(t, executor.calls); checked != 1 {
				t.Fatalf("checked = %d, want 1", checked)
			}

			var matched bool
			for _, call := range executor.calls {
				if !strings.Contains(call.Cypher, tc.wantRelMatch) {
					continue
				}
				matched = true
				if strings.Contains(call.Cypher, staleRuntimeServicesRepoReason) {
					t.Fatalf("Cypher must not hardcode %q:\n%s", staleRuntimeServicesRepoReason, call.Cypher)
				}
				if !strings.Contains(call.Cypher, "rel.reason = row.reason") {
					t.Fatalf("Cypher missing rel.reason = row.reason:\n%s", call.Cypher)
				}
				rowsOut := call.Parameters["rows"].([]map[string]any)
				gotReason, _ := rowsOut[0]["reason"].(string)
				if gotReason != tc.wantReason {
					t.Fatalf("row[reason] = %q, want %q", gotReason, tc.wantReason)
				}
				if gotReason == "" || gotReason == staleRuntimeServicesRepoReason {
					t.Fatalf("row[reason] = %q must be non-empty and never %q", gotReason, staleRuntimeServicesRepoReason)
				}
			}
			if !matched {
				t.Fatalf("statement matching %q not found", tc.wantRelMatch)
			}
		})
	}
}
