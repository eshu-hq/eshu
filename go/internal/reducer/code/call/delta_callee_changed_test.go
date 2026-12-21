// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// TestCodeCallDeltaScopeAnchorsOnCallerFileNotCalleeFile pins the builder
// half of the #10023 gap 2 contract: a delta file scope binds rows and the
// refresh retract by the caller's file, never by the callee's. When only
// the callee's file (bar.py) changed, a row sourced in the unchanged
// caller (foo.py) keeps its caller->callee partition and carries no
// delta_projection, so the caller-anchored retract the refresh owns
// (source.path IN delta_file_paths) cannot reach it; a row sourced in the
// changed file joins the file-scoped delta partition.
func TestCodeCallDeltaScopeAnchorsOnCallerFileNotCalleeFile(t *testing.T) {
	t.Parallel()

	createdAt := time.Date(2026, time.November, 7, 10, 0, 0, 0, time.UTC)
	contextByRepoID := map[string]sharedintent.ProjectionContext{
		"repo-a": {
			ScopeID:      "scope-a",
			SourceRunID:  "run-1",
			GenerationID: "gen-delta",
		},
	}
	deltaScopesByRepoID := map[string]DeltaFileScope{
		"repo-a": {
			filePaths:      []string{"/repo/bar.py"},
			partitionPaths: []string{"bar.py"},
		},
	}
	rows := []map[string]any{
		{
			"repo_id":          "repo-a",
			"caller_entity_id": "entity:foo-handle",
			"callee_entity_id": "entity:bar-new",
			"caller_file":      "foo.py",
			"callee_file":      "bar.py",
		},
		{
			"repo_id":          "repo-a",
			"caller_entity_id": "entity:bar-new",
			"callee_entity_id": "entity:qux",
			"caller_file":      "bar.py",
			"callee_file":      "qux.py",
		},
	}

	intents := BuildSharedIntentRows(rows, contextByRepoID, createdAt, EvidenceSource, deltaScopesByRepoID)
	if got, want := len(intents), 2; got != want {
		t.Fatalf("len(intents) = %d, want %d", got, want)
	}
	byCaller := make(map[string]sharedintent.Row, len(intents))
	for _, intent := range intents {
		caller, _ := intent.Payload["caller_entity_id"].(string)
		byCaller[caller] = intent
	}

	unchanged := byCaller["entity:foo-handle"]
	if got, want := unchanged.PartitionKey, "entity:foo-handle->entity:bar-new"; got != want {
		t.Fatalf("unchanged-caller PartitionKey = %q, want unscoped %q", got, want)
	}
	if _, flagged := unchanged.Payload["delta_projection"]; flagged {
		t.Fatalf("unchanged-caller row carries delta_projection=%#v, want no flag", unchanged.Payload["delta_projection"])
	}
	if _, present := unchanged.Payload["delta_file_paths"]; present {
		t.Fatalf("unchanged-caller row carries delta_file_paths=%#v, want none", unchanged.Payload["delta_file_paths"])
	}

	changed := byCaller["entity:bar-new"]
	if got, want := changed.PartitionKey, RefreshPartitionKeyForDelta("repo-a", []string{"bar.py"}); got != want {
		t.Fatalf("changed-caller PartitionKey = %q, want file-scoped %q", got, want)
	}
	if got, want := changed.Payload["delta_projection"], true; got != want {
		t.Fatalf("changed-caller delta_projection = %#v, want %#v", got, want)
	}
	if got, want := changed.Payload["delta_file_paths"], []string{"/repo/bar.py"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("changed-caller delta_file_paths = %#v, want %#v", got, want)
	}

	refreshes := BuildRefreshIntentsWithDeltaFileScopes(
		contextByRepoID, deltaScopesByRepoID, map[string]struct{}{"repo-a": {}}, createdAt,
	)
	if got, want := len(refreshes), 1; got != want {
		t.Fatalf("len(refreshes) = %d, want %d", got, want)
	}
	gotPaths, ok := refreshes[0].Payload["delta_file_paths"].([]string)
	if !ok {
		t.Fatalf("refresh delta_file_paths type = %T, want []string", refreshes[0].Payload["delta_file_paths"])
	}
	if want := []string{"/repo/bar.py"}; !reflect.DeepEqual(gotPaths, want) {
		t.Fatalf("refresh delta_file_paths = %#v, want %#v (changed callee path only)", gotPaths, want)
	}
}
