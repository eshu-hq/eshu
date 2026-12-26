// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package export

import "testing"

// TestRecordSectionsPrefersBodyTextContentInOrder pins the Wave 2 migration of
// recordSections to textutil.FirstNonEmpty: the section content is the first
// non-blank of body, text, then content, and heading/ref fall back to their
// defaults with surrounding whitespace trimmed.
func TestRecordSectionsPrefersBodyTextContentInOrder(t *testing.T) {
	t.Parallel()

	sections := recordSections(exportRecord{Body: "body wins", Text: "text loses", Content: "content loses"})
	if len(sections) != 1 {
		t.Fatalf("recordSections(body) produced %d sections, want 1", len(sections))
	}
	if got := sections[0].content; got != "body wins" {
		t.Fatalf("content = %q, want body to win", got)
	}

	sections = recordSections(exportRecord{
		Title:   "  Custom Title  ",
		Body:    "   ",
		Text:    "",
		Content: "  fallback content  ",
		ID:      "  record-1  ",
	})
	if len(sections) != 1 {
		t.Fatalf("recordSections(content fallback) produced %d sections, want 1", len(sections))
	}
	if got := sections[0].content; got != "fallback content" {
		t.Fatalf("content = %q, want trimmed content fallback", got)
	}
	if got := sections[0].heading; got != "Custom Title" {
		t.Fatalf("heading = %q, want trimmed title", got)
	}
	if got := sections[0].ref; got != "record-1" {
		t.Fatalf("ref = %q, want trimmed record ID", got)
	}
}

// TestRecordSectionsBlankRecordFallsBackToDefaults pins the all-blank edge of
// the same migration: an empty record yields no sections and is unsupported,
// while a deleted-but-empty record still surfaces with the "Export body"
// heading and "body" ref defaults.
func TestRecordSectionsBlankRecordFallsBackToDefaults(t *testing.T) {
	t.Parallel()

	if got := recordSections(exportRecord{}); len(got) != 0 {
		t.Fatalf("recordSections(empty) produced %d sections, want none", len(got))
	}
	sections := recordSections(exportRecord{Deleted: true})
	if len(sections) != 1 {
		t.Fatalf("recordSections(deleted empty) produced %d sections, want 1", len(sections))
	}
	if got := sections[0].heading; got != "Export body" {
		t.Fatalf("heading = %q, want default heading", got)
	}
	if got := sections[0].ref; got != "body" {
		t.Fatalf("ref = %q, want default ref", got)
	}
	if !unsupportedRecord(exportRecord{}) {
		t.Fatal("unsupportedRecord(empty) = false, want true")
	}
	if unsupportedRecord(exportRecord{Body: "x"}) {
		t.Fatal("unsupportedRecord(with body) = true, want false")
	}
	if unsupportedRecord(exportRecord{Comments: []recordSection{{Body: "c"}}}) {
		t.Fatal("unsupportedRecord(with comments) = true, want false")
	}
}
