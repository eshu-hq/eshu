// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRunSupplyChainFieldsWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"provider":"github_actions","run_id":"1","workflow_id":"wf-1",
		"workflow_path":".github/workflows/ci.yml","triggering_actor":"octo",
		"head_commit":{"sha":"abc","tree_id":"tree","timestamp":"2026-01-02T03:04:05Z","author_name":"a","committer_name":"c"},
		"pull_requests":[{"number":7,"provider_pull_request_id":"700","url":"https://example.test/pull/7",
			"head_ref":"feature","head_sha":"h1","base_ref":"main","base_sha":"b1"}],
		"referenced_workflows":[{"path":"o/r/.github/workflows/build.yml@v1","sha":"s1","ref":"refs/tags/v1"}]}`,
		Run{
			Provider:        "github_actions",
			RunID:           "1",
			WorkflowID:      new("wf-1"),
			WorkflowPath:    new(".github/workflows/ci.yml"),
			TriggeringActor: new("octo"),
			HeadCommit: &HeadCommit{
				SHA: new("abc"), TreeID: new("tree"), Timestamp: new("2026-01-02T03:04:05Z"),
				AuthorName: new("a"), CommitterName: new("c"),
			},
			PullRequests: []PullRequestRef{{
				Number: new(int64(7)), ProviderPullRequestID: new("700"), URL: new("https://example.test/pull/7"),
				HeadRef: new("feature"), HeadSHA: new("h1"), BaseRef: new("main"), BaseSHA: new("b1"),
			}},
			ReferencedWorkflows: []ReferencedWorkflow{{
				Path: new("o/r/.github/workflows/build.yml@v1"), SHA: new("s1"), Ref: new("refs/tags/v1"),
			}},
		})
}

func TestDeploymentEventProviderRepositoryIDWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"provider":"github","deployment_id":"9","environment":"prod","sha":"abc",
		"provider_repository_id":"github.com/eshu-hq/eshu"}`,
		DeploymentEvent{
			Provider: "github", DeploymentID: "9", Environment: "prod", SHA: "abc",
			ProviderRepositoryID: new("github.com/eshu-hq/eshu"),
		})
}

func TestRunRefsOmitUnsetFields(t *testing.T) {
	t.Parallel()

	assertEncodes(t, Run{Provider: "p", RunID: "1"}, `{"provider":"p","run_id":"1"}`)
	assertEncodes(t, HeadCommit{}, `{}`)
	assertEncodes(t, PullRequestRef{}, `{}`)
	assertEncodes(t, ReferencedWorkflow{}, `{}`)
}

// assertWireShape decodes wire into T, requires every field to land on the
// struct field want names, and requires want to encode back to exactly wire.
func assertWireShape[T any](t *testing.T, wire string, want T) {
	t.Helper()
	var got T
	if err := json.Unmarshal([]byte(wire), &got); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %#v, want %#v", got, want)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var gotWire, wantWire map[string]any
	if err := json.Unmarshal(encoded, &gotWire); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	if err := json.Unmarshal([]byte(wire), &wantWire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(gotWire, wantWire) {
		t.Fatalf("encoded = %s, want %s", encoded, wire)
	}
}

// assertEncodes requires value to encode to exactly want, which pins the
// omitempty behavior of its optional fields.
func assertEncodes(t *testing.T, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal = %s, want %s", got, want)
	}
}
