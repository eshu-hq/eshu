// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"fmt"
	"sort"
	"testing"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	canonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
)

const (
	provenanceReplayContainerUID  = "oci-descriptor://registry.example.invalid/replay/provenance@" + provenanceReplayContainerDigest
	provenanceReplayBaseUID       = "oci-descriptor://registry.example.invalid/replay/base@" + provenanceReplayBaseDigest
	provenanceReplayContainerRepo = "oci-registry://registry.example.invalid/replay/provenance"
	provenanceReplayBaseRepo      = "oci-registry://registry.example.invalid/replay/base"
)

type discardProvenanceReplayIntentWriter struct{}

func (discardProvenanceReplayIntentWriter) Enqueue(
	_ context.Context,
	intents []runtime.ReducerIntent,
) (runtime.IntentResult, error) {
	return runtime.IntentResult{Count: len(intents)}, nil
}

func newProvenanceReplayProjectorRuntime(executor provenanceReplayExecutor) *runtime.Runtime {
	canonicalWriter := canonicalwriter.NewCanonicalNodeWriter(executor, 500, nil)
	return &runtime.Runtime{
		CanonicalWriter: canonicalWriter,
		ContentWriter:   &content.MemoryWriter{},
		IntentWriter:    discardProvenanceReplayIntentWriter{},
	}
}

func projectProvenanceReplayCanonicalGeneration(
	ctx context.Context,
	t *testing.T,
	runtime *runtime.Runtime,
	generation provenanceReplayGeneration,
) {
	t.Helper()
	if _, err := runtime.Project(ctx, generation.scope, generation.generation, generation.facts); err != nil {
		t.Fatalf("project %s canonical nodes: %v", generation.generation.GenerationID, err)
	}
}

func assertProvenanceReplayCanonicalImages(
	ctx context.Context,
	t *testing.T,
	executor provenanceReplayExecutor,
	generationID string,
) {
	t.Helper()
	assertProvenanceReplayCanonicalImage(ctx, t, executor, provenanceReplayCanonicalImage{
		uid: provenanceReplayContainerUID, digest: provenanceReplayContainerDigest,
		repositoryID: provenanceReplayContainerRepo, generationID: generationID,
	})
	assertProvenanceReplayCanonicalImage(ctx, t, executor, provenanceReplayCanonicalImage{
		uid: provenanceReplayBaseUID, digest: provenanceReplayBaseDigest,
		repositoryID: provenanceReplayBaseRepo, generationID: generationID,
	})
}

type provenanceReplayCanonicalImage struct {
	uid          string
	digest       string
	repositoryID string
	generationID string
}

func assertProvenanceReplayCanonicalImage(
	ctx context.Context,
	t *testing.T,
	executor provenanceReplayExecutor,
	want provenanceReplayCanonicalImage,
) {
	t.Helper()
	rows, err := executor.readRows(ctx, `MATCH (node:OciImageManifest {uid: $uid})
RETURN labels(node) AS labels, node.uid AS uid, node.digest AS digest,
       node.repository_id AS repository_id, node.evidence_source AS evidence_source,
       node.scope_id AS scope_id, node.generation_id AS generation_id`, map[string]any{"uid": want.uid})
	if err != nil {
		t.Fatalf("read canonical image %q: %v", want.uid, err)
	}
	if len(rows) != 1 {
		t.Fatalf("canonical image %q rows = %#v, want one", want.uid, rows)
	}
	row := rows[0]
	assertProvenanceReplayLabels(t, row["labels"], []string{"ContainerImage", "OciImageManifest"})
	for key, expected := range map[string]any{
		"uid": want.uid, "digest": want.digest, "repository_id": want.repositoryID,
		"evidence_source": "projector/oci_registry", "scope_id": provenanceReplayScopeID,
		"generation_id": want.generationID,
	} {
		if actual := row[key]; actual != expected {
			t.Errorf("canonical image %q %s = %#v, want %#v", want.uid, key, actual, expected)
		}
	}
}

func assertProvenanceReplayLabels(t *testing.T, value any, want []string) {
	t.Helper()
	var got []string
	switch labels := value.(type) {
	case []any:
		got = make([]string, 0, len(labels))
		for _, label := range labels {
			got = append(got, fmt.Sprint(label))
		}
	case []string:
		got = append(got, labels...)
	default:
		t.Fatalf("canonical image labels have type %T, want list", value)
	}
	sort.Strings(got)
	sort.Strings(want)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("canonical image labels = %v, want %v", got, want)
	}
}

func (e provenanceReplayExecutor) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return e.Execute(ctx, cypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}
