// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// remoteStateIndex builds the canonical index the deferred backfill loads:
// the reader's extracted reads plus the network repository as the single
// owner of the read's state key (its bucket unresolved, so only the
// unique-key fallback can link it).
func remoteStateIndex(dataSources []any) relationships.TerraformRemoteStateIndex {
	key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "network/terraform.tfstate"}
	return relationships.TerraformRemoteStateIndex{
		Reads: relationships.ExtractTerraformRemoteStateReads("repository:r_app", "", "", "data.tf", dataSources),
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{key: {{
			Row: tfstatebackend.TerraformBackendRow{
				RepoID: "repository:r_network", ScopeID: "git-repository-scope:repository:r_network",
				CommitID: "gen-network", BackendKind: "s3",
			},
			StateKey: key.StateKey, Bucket: "${var.env}-tfstate", BucketExact: false,
		}}},
	}
}

// TestCrossRepoResolutionRemoteStateResolvesThenRetracts pins issue #12701
// end to end through the production resolution seams: the evidence the
// deferred backfill builds for a `data "terraform_remote_state"` read whose
// interpolated bucket names a key one other repository owns materializes
// READS_CONFIG_FROM with evidence_type terraform_remote_state, and replaying
// the generation after the data block is removed emits a retract for the
// source repository.
func TestCrossRepoResolutionRemoteStateResolvesThenRetracts(t *testing.T) {
	t.Parallel()

	read := []any{map[string]any{
		"name": "terraform_remote_state.network", "data_type": "terraform_remote_state",
		"data_name": "network", "backend": "s3", "path": "data.tf",
		"remote_state_locator": map[string]any{
			"bucket": "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
			"key": "network/terraform.tfstate", "key_is_literal": true,
		},
	}}
	evidence := relationships.ResolveTerraformRemoteStateEvidence(remoteStateIndex(read), nil).Evidence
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

	// Replay with the data block removed: the reader carries no read, so the
	// backfill builds no remote-state evidence for r_app.
	replayed := relationships.ResolveTerraformRemoteStateEvidence(remoteStateIndex(nil), nil).Evidence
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
