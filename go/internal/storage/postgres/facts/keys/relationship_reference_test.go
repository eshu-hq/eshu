// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

type failingJSONMarshaler struct {
	err error
}

func (f failingJSONMarshaler) MarshalJSON() ([]byte, error) {
	return nil, f.err
}

func TestRelationshipReferenceCandidateKeyDerivationAndRefresh(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, nil, nil); err != nil {
		t.Fatalf("nil error = %v", err)
	}
	if rows := RelationshipReferenceCandidateKeyRows(nil); rows != nil {
		t.Fatalf("nil rows = %v", rows)
	}
	if rows, err := RelationshipReferenceCandidateKeyRowsStrict(nil); err != nil || rows != nil {
		t.Fatalf("nil strict rows = %v, %v", rows, err)
	}
	if err := insertRelationshipReferenceCandidateKeyBatch(ctx, &fakeKeyExecQueryer{}, nil); err != nil {
		t.Fatalf("empty batch error = %v", err)
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{{FactID: " "}}); err != nil {
		t.Fatalf("blank fact IDs error = %v", err)
	}

	rich := facts.Envelope{
		FactID:       "ref-1",
		ScopeID:      "git:repo-a",
		GenerationID: "gen-1",
		FactKind:     "file",
		Payload: map[string]any{
			"repo_id":       "REPO-A",
			"artifact_type": "argocd",
			"content":       "kind: Application\ngitfs_remotes:\n  - https://example.com/a.git",
			"content_path":  "deploy/app.yaml",
			"extra_num":     42,
			"nil_field":     nil,
			"parsed_file_data": map[string]any{
				"argocd_applications":    []map[string]any{{"name": "app"}},
				"argocd_applicationsets": []map[string]string{{"name": "appset"}},
				"flux_git_repositories":  []any{map[string]any{"url": "https://example.com/flux"}},
			},
			"nested_strings": map[string]string{"note": `"artifact_type": "argocd" "argocd_applications": [{ "argocd_applicationsets": [{ "flux_git_repositories": [{`},
			"raw":            json.RawMessage(`{"k":"kind: application"}`),
			"slice_str":      []string{"kind: application"},
			"slice_any":      []any{struct{ A int }{A: 1}},
		},
	}
	var rawRow RelationshipReferenceCandidateKeyRow
	scanRelationshipReferenceMarkers(map[string]any{"bad_raw": json.RawMessage(`{not json kind: application`)}, &rawRow)
	if !rawRow.UMKindApplication {
		t.Fatal("scanRelationshipReferenceMarkers should fall back to string scan on invalid json.RawMessage")
	}
	tomb := facts.Envelope{FactID: "tomb", FactKind: "content", IsTombstone: true, Payload: map[string]any{}}
	other := facts.Envelope{FactID: "other", FactKind: "repository", Payload: map[string]any{}}
	gcp := facts.Envelope{FactID: "gcp", ScopeID: "repository:acme/web", FactKind: cloud.GCPCloudRelationshipFactKind, Payload: map[string]any{"content_body": "body", "path": "x"}}

	rows := RelationshipReferenceCandidateKeyRows([]facts.Envelope{rich, tomb, other, gcp})
	if len(rows) != 2 {
		t.Fatalf("derived rows = %d, want 2", len(rows))
	}
	if !rows[0].ContentArgoCDKind || !rows[0].ContentSaltGitfs || !rows[0].FluxGitNonEmpty ||
		!rows[0].UMKindApplication || !rows[0].UMArtifactArgoCD || !rows[0].UMArgoCDApplications ||
		!rows[0].UMArgoCDApplicationsets || !rows[0].UMFluxGitRepositories || rows[0].SourceRepoID != "repo-a" {
		t.Fatalf("unexpected rich row flags: %+v", rows[0])
	}
	if RelationshipReferencePayloadText(map[string]any{"n": 7}, "n") != "7" ||
		RelationshipReferencePayloadText(map[string]any{"n": nil}, "missing") != "" ||
		RelationshipReferencePathText(map[string]any{"relative_path": nil}) != "" ||
		RelationshipReferenceContentText(map[string]any{}) != "" ||
		RelationshipReferenceFluxGitNonEmpty(map[string]any{"parsed_file_data": map[string]any{"flux_git_repositories": []map[string]any{{"a": 1}}}}) != true ||
		isNonEmptyObjectSlice(nil) || isNonEmptyObjectSlice([]any{}) || isNonEmptyObjectSlice([]int{1}) {
		t.Fatal("unexpected helper edge-case behavior")
	}
	if ids := AcceptedFactIDs([]facts.Envelope{{FactID: ""}, {FactID: "a"}, {FactID: "a"}}); len(ids) != 1 || ids[0] != "a" {
		t.Fatalf("AcceptedFactIDs = %v, want [a]", ids)
	}

	// Marshal failure skips in non-strict, propagates in strict & Refresh.
	bad := facts.Envelope{FactID: "bad", FactKind: "file", Payload: map[string]any{"fn": func() {}}}
	if len(RelationshipReferenceCandidateKeyRows([]facts.Envelope{bad})) != 0 {
		t.Fatal("non-strict rows should skip marshal error")
	}
	if _, err := RelationshipReferenceCandidateKeyRowsStrict([]facts.Envelope{bad}); err == nil {
		t.Fatal("strict rows should return marshal error")
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{bad}); err == nil {
		t.Fatal("Refresh should propagate marshal error")
	}

	dbExec := &fakeKeyExecQueryer{}
	batch := make([]facts.Envelope, 0, relationshipReferenceCandidateKeyBatchSize+2)
	for i := 0; i < relationshipReferenceCandidateKeyBatchSize+2; i++ {
		e := gcp
		e.FactID = fmt.Sprintf("r-%d", i)
		batch = append(batch, e)
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, dbExec, batch); err != nil {
		t.Fatalf("Refresh batch error = %v", err)
	}
	if len(dbExec.calls) != 3 {
		t.Fatalf("exec calls = %d, want 3", len(dbExec.calls))
	}
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{}, []facts.Envelope{other}); err != nil {
		t.Fatalf("no-op refresh for skipped kind error = %v", err)
	}

	delErr := errors.New("del fail")
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{0: delErr}}, batch[:1]); !errors.Is(err, delErr) {
		t.Fatalf("delete error = %v, want wrapped %v", err, delErr)
	}
	insErr := errors.New("ins fail")
	if err := RefreshRelationshipReferenceCandidateKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{1: insErr}}, batch[:1]); !errors.Is(err, insErr) {
		t.Fatalf("insert error = %v, want wrapped %v", err, insErr)
	}
}

func TestDeriveRelationshipReferenceCandidateKeyRowErrorsReturnFalseAndWrapCause(t *testing.T) {
	t.Parallel()

	marshalSentinel := errors.New("marshal boom")
	badMarshal := facts.Envelope{
		FactID:   "bad-marshal",
		FactKind: "file",
		Payload:  map[string]any{"broken": failingJSONMarshaler{err: marshalSentinel}},
	}
	row, ok, err := DeriveRelationshipReferenceCandidateKeyRow(badMarshal)
	if ok {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(badMarshal) ok = true, want false (row=%+v)", row)
	}
	if !errors.Is(err, marshalSentinel) {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(badMarshal) error = %v, want wrapped %v", err, marshalSentinel)
	}
	if !strings.Contains(err.Error(), "marshal relationship reference payload") {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(badMarshal) error = %q, want marshal context", err.Error())
	}

	overflowToken := facts.Envelope{
		FactID:   "bad-token",
		FactKind: "file",
		Payload:  map[string]any{"overflow": json.RawMessage("1e999")},
	}
	row, ok, err = DeriveRelationshipReferenceCandidateKeyRow(overflowToken)
	if ok {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(overflowToken) ok = true, want false (row=%+v)", row)
	}
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(overflowToken) error = %v, want wrapped *json.UnmarshalTypeError", err)
	}
	if !strings.Contains(err.Error(), "extract relationship reference tokens") {
		t.Fatalf("DeriveRelationshipReferenceCandidateKeyRow(overflowToken) error = %q, want token extraction context", err.Error())
	}
}
