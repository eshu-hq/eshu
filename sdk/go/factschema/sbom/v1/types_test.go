// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"testing"
)

func TestDocumentAndStatementSubjectKindAndIDJSON(t *testing.T) {
	t.Parallel()

	kind := "ec2_instance"
	id := "i-0123456789abcdef0"

	doc := Document{
		DocumentID:  "doc-1",
		SubjectKind: &kind,
		SubjectID:   &id,
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal Document: %v", err)
	}
	var gotDoc Document
	if err := json.Unmarshal(rawDoc, &gotDoc); err != nil {
		t.Fatalf("unmarshal Document: %v", err)
	}
	if gotDoc.SubjectKind == nil || *gotDoc.SubjectKind != kind {
		t.Fatalf("Document.SubjectKind = %v, want %q", gotDoc.SubjectKind, kind)
	}
	if gotDoc.SubjectID == nil || *gotDoc.SubjectID != id {
		t.Fatalf("Document.SubjectID = %v, want %q", gotDoc.SubjectID, id)
	}

	stmt := Statement{
		StatementID: "stmt-1",
		SubjectKind: &kind,
		SubjectID:   &id,
	}
	rawStmt, err := json.Marshal(stmt)
	if err != nil {
		t.Fatalf("marshal Statement: %v", err)
	}
	var gotStmt Statement
	if err := json.Unmarshal(rawStmt, &gotStmt); err != nil {
		t.Fatalf("unmarshal Statement: %v", err)
	}
	if gotStmt.SubjectKind == nil || *gotStmt.SubjectKind != kind {
		t.Fatalf("Statement.SubjectKind = %v, want %q", gotStmt.SubjectKind, kind)
	}
	if gotStmt.SubjectID == nil || *gotStmt.SubjectID != id {
		t.Fatalf("Statement.SubjectID = %v, want %q", gotStmt.SubjectID, id)
	}
}
