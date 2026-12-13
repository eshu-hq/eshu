// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func remoteStateFileEnvelope(repoID, path string, parsed map[string]any) facts.Envelope {
	return facts.Envelope{
		ScopeID:  repoID,
		FactKind: "file",
		Payload:  map[string]any{"repo_id": repoID, "relative_path": path, "parsed_file_data": parsed},
	}
}

// TestCrossRepoResolutionRemoteStateResolvesThenRetracts pins issue #12701
// end to end through the production discovery and resolution seams: a
// `data "terraform_remote_state"` read whose interpolated bucket names a key
// one other repository owns materializes READS_CONFIG_FROM with
// evidence_type terraform_remote_state, and replaying the generation after
// the data block is removed emits a retract for the source repository.
func TestCrossRepoResolutionRemoteStateResolvesThenRetracts(t *testing.T) {
	t.Parallel()

	owner := remoteStateFileEnvelope("repository:r_network", "backend.tf", map[string]any{
		"terraform_backends": []any{map[string]any{
			"backend_kind": "s3", "path": "backend.tf",
			"bucket": "${var.env}-tfstate", "bucket_is_literal": false,
			"key": "network/terraform.tfstate", "key_is_literal": true,
		}},
	})
	reader := remoteStateFileEnvelope("repository:r_app", "data.tf", map[string]any{
		"terraform_data_sources": []any{map[string]any{
			"name": "terraform_remote_state.network", "data_type": "terraform_remote_state",
			"data_name": "network", "backend": "s3", "path": "data.tf",
			"remote_state_locator": map[string]any{
				"bucket": "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
				"key": "network/terraform.tfstate", "key_is_literal": true,
			},
		}},
	})
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_network", Aliases: []string{"network-stack"}},
		{RepoID: "repository:r_app", Aliases: []string{"app-stack"}},
	}

	evidence := relationships.DiscoverEvidence([]facts.Envelope{owner, reader}, catalog)
	writer := &recordingRepoDependencyIntentWriter{}
	handler := CrossRepoRelationshipHandler{EvidenceLoader: &fakeEvidenceFactLoader{facts: evidence}, IntentWriter: writer}
	if _, err := handler.Resolve(context.Background(), "git-repository-scope:repository:r_app", "gen-1"); err != nil {
		t.Fatalf("Resolve(gen-1) error = %v", err)
	}
	var upsert map[string]any
	for _, batch := range writer.rows {
		for _, row := range batch {
			if stringValue(row.Payload["relationship_type"]) == string(relationships.RelReadsConfigFrom) {
				upsert = row.Payload
			}
		}
	}
	if upsert == nil {
		t.Fatalf("intent rows = %#v, want a READS_CONFIG_FROM row", writer.rows)
	}
	for key, want := range map[string]string{
		"repo_id":        "repository:r_app",
		"target_repo_id": "repository:r_network",
		"evidence_type":  "terraform_remote_state",
		"source_tool":    "terraform",
	} {
		if got := stringValue(upsert[key]); got != want {
			t.Fatalf("payload[%q] = %q, want %q", key, got, want)
		}
	}

	// Replay with the data block removed: the reader file carries no
	// terraform_data_sources, so discovery yields nothing for r_app.
	removed := remoteStateFileEnvelope("repository:r_app", "data.tf", map[string]any{})
	replayed := relationships.DiscoverEvidence([]facts.Envelope{owner, removed}, catalog)
	retractWriter := &recordingRepoDependencyIntentWriter{}
	retractHandler := CrossRepoRelationshipHandler{EvidenceLoader: &fakeEvidenceFactLoader{facts: replayed}, IntentWriter: retractWriter}
	if _, err := retractHandler.Resolve(context.Background(), "git-repository-scope:repository:r_app", "gen-2"); err != nil {
		t.Fatalf("Resolve(gen-2) error = %v", err)
	}
	if len(retractWriter.rows) != 1 || len(retractWriter.rows[0]) != 1 {
		t.Fatalf("replay intent rows = %#v, want one retract row", retractWriter.rows)
	}
	row := retractWriter.rows[0][0]
	if stringValue(row.Payload["action"]) != "retract" || stringValue(row.Payload["repo_id"]) != "repository:r_app" {
		t.Fatalf("replay row payload = %#v, want retract for repository:r_app", row.Payload)
	}
}
