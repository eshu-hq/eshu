// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// The markers name the two statements of the service story supply-chain
// missing-identity path, in the order it runs them: the container image
// identity list read (container_image_identity_v3_sql.go,
// listContainerImageIdentitiesQuery) and the candidate explanation read
// (container_image_candidate_explanation.go,
// explainContainerImageCandidateQuery), whose work_match CTE reads
// workflow_work_items.
const (
	contextIdentityListMarker = "FROM container_image_identity_current_supports AS support"
	contextExplainMarker      = "FROM workflow_work_items AS work"
)

// contextWorkflowImageRef is the tagged deployment image reference the
// seeded deployment evidence carries. The tag matters: a repo-only
// reference answers from StoryRepoOnlyImageCandidateDetail without any
// store read, so only a tagged (or digested) candidate walks the story
// into the identity list and, on a miss, the explanation read.
const contextWorkflowImageRef = "registry.example/team/app:latest"

// contextWorkflowRow is hitRow widened with one container-image deployment
// evidence artifact: matched_value carries the image reference and
// evidence_kind marks it an image, the pair StoryMatchedImageRef requires
// before serviceStoryDeploymentImageRefs surfaces the reference from the
// graph deployment evidence (BuildGraphDeploymentEvidence copies both
// fields onto the artifact row). The SQL recorder answers as an empty
// database does, so the identity list misses and the story explains the
// miss. The registered context overview probes cannot reach the
// explanation read: hitRow carries no image evidence, so the supply-chain
// enrichment stops at deployment_image_reference_missing.
func contextWorkflowRow() map[string]any {
	row := hitRow()
	row["evidence_kind"] = "container_image"
	row["matched_value"] = contextWorkflowImageRef
	return row
}

// driveContextWorkflowStory serves the service story route once, through
// the production entity handler wiring, with the graph answering rows for
// every statement.
func driveContextWorkflowStory(sql *audit.Recorder, graph *audit.GraphRecorder, rows func(string) []map[string]any) {
	graph.Rows = rows
	serve(context.Background(), wiredEntityHandler(sql, graph),
		"/api/v0/services/svc/story?repo="+canonicalProbeRepo, "")
}

// TestContextWorkflowSeededProbeReachesTheExplanationRead pins the seeded
// probe: a found service whose deployment evidence names a tagged image
// with no resolved identity runs the explanation read. The declaration
// test's remaining-undeclared check (UndeclaredFor) is subset-based — it
// only reports used stores outside the declared set — so on its own it
// would pass if the probe stopped before the explanation and used nothing
// undeclared; this pin and that test's token-presence check are what keep
// the subset check from passing vacuously. The plain graph hit is the
// control: with no image evidence the same route issues neither read.
func TestContextWorkflowSeededProbeReachesTheExplanationRead(t *testing.T) {
	issued := func(statements []audit.Statement) (list, explain bool) {
		for _, statement := range statements {
			list = list || strings.Contains(statement.SQL, contextIdentityListMarker)
			explain = explain || strings.Contains(statement.SQL, contextExplainMarker)
		}
		return list, explain
	}

	seeded := &audit.Recorder{}
	driveContextWorkflowStory(seeded, &audit.GraphRecorder{}, func(string) []map[string]any {
		return []map[string]any{contextWorkflowRow()}
	})
	if list, explain := issued(seeded.Statements()); !list || !explain {
		t.Errorf("the seeded probe ran the identity list=%v and the explanation read=%v; want both", list, explain)
	}

	plain := &audit.Recorder{}
	driveContextWorkflowStory(plain, &audit.GraphRecorder{}, func(string) []map[string]any {
		return []map[string]any{hitRow()}
	})
	if list, explain := issued(plain.Statements()); list || explain {
		t.Errorf("RED: the plain graph hit ran the identity list=%v and the explanation read=%v; the seeded image evidence is not what reaches them", list, explain)
	}
}

// TestContextWorkflowWorkItemsStoreIsDeclared is the RED/GREEN pair for
// read_table:workflow_work_items on platform_impact.context_overview.
// explainContainerImageCandidateQuery's work_match CTE projects the latest
// OCI registry work item's status and last_failure_class;
// ExplainContainerImageCandidate ships them in the story's
// missing-evidence detail as workflow_status and failure_class, so the
// table answers the capability and the matrix must name it: the audit
// fails while the declaration omits the token and passes once it names
// it. The statement's ingestion_scopes and scope_generations joins are
// structural (active-generation lifecycle), and its fact_records read is
// already declared, so workflow_work_items is the only store this pair
// adds.
//
// The identity list read ahead of the explanation also reaches
// read_table:container_image_identity_supports on this drive. That read
// is the supply-chain identity evidence the story attaches, declared on
// the supply_chain.container_image_identities capabilities; its
// attribution to this capability is dispositioned by the final root
// census slice of #11212, separately from this pair, so
// the remaining-undeclared check confines what is left to that one token:
// a new answering read on this route fails here until it is declared or
// dispositioned.
func TestContextWorkflowWorkItemsStoreIsDeclared(t *testing.T) {
	const capability = "platform_impact.context_overview"
	recorder := &audit.Recorder{}
	graph := &audit.GraphRecorder{}
	driveContextWorkflowStory(recorder, graph, func(string) []map[string]any {
		return []map[string]any{contextWorkflowRow()}
	})

	used := audit.Union(
		audit.Classify(recorder.Statements()...),
		audit.ClassifyGraph(graph.Reads()...),
	)
	token := audit.ReadTablePrefix + "workflow_work_items"
	if _, ok := used.Stores[token]; !ok {
		t.Fatalf("the seeded probe does not read %s; reached stores: %v", token, used.Stores)
	}
	declared := declaredStores(t)[capability]
	separatelyTracked := audit.ReadTablePrefix + "container_image_identity_supports"
	for _, violation := range audit.UndeclaredFor(capability, declared, used) {
		if violation.Store != separatelyTracked {
			t.Errorf("%s reads %s but declares %v", capability, violation, declared)
		}
	}
}
