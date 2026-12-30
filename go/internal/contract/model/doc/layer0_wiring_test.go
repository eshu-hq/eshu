// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package doc

import (
	"testing"
)

func TestLayer0DocContract(t *testing.T) {
	if FamilyDocument != "documentation_document_graph" {
		t.Fatalf("FamilyDocument = %q, want %q", FamilyDocument, "documentation_document_graph")
	}
	if LabelDocument != "DocumentationDocument" {
		t.Fatalf("LabelDocument = %q, want %q", LabelDocument, "DocumentationDocument")
	}
	if EvidenceSourceDocument != "reducer/documentation-document" {
		t.Fatalf("EvidenceSourceDocument = %q, want %q", EvidenceSourceDocument, "reducer/documentation-document")
	}
	if TargetKindRepositoryRemoteURL != "repository_remote_url" {
		t.Fatalf("TargetKindRepositoryRemoteURL = %q, want %q", TargetKindRepositoryRemoteURL, "repository_remote_url")
	}
	if RelDocumentedIn != "DOCUMENTED_IN" || RelReferencesWorkItem != "REFERENCES_WORK_ITEM" {
		t.Fatalf("unexpected doc relationship constants: %q / %q", RelDocumentedIn, RelReferencesWorkItem)
	}
	f := Fence{GenerationID: "g1"}
	if f.After(f) {
		t.Fatalf("fence must not be After itself")
	}
	w := Write{ScopeID: "s", GenerationID: "g"}
	_ = w
}
