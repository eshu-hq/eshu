// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fixtures

import (
	"strings"
	"testing"
)

// TestConfigParserRowShape pins the parser row shape both drift-evidence
// families share: one copy here, imported at every use site.
func TestConfigParserRowShape(t *testing.T) {
	row := ConfigParserRow("aws_instance", "web")
	for _, want := range []string{
		`"name":"aws_instance.web"`,
		`"resource_type":"aws_instance"`,
		`"resource_name":"web"`,
		`"path":"main.tf"`,
		`"lang":"hcl"`,
	} {
		if !strings.Contains(row, want) {
			t.Errorf("ConfigParserRow() = %s, missing %s", row, want)
		}
	}
	arr := ConfigResourcesArray(row, row)
	if !strings.HasPrefix(string(arr), "[") || !strings.HasSuffix(string(arr), "]") {
		t.Errorf("ConfigResourcesArray() = %s, want JSON array shape", arr)
	}
}

// TestPadQueueFakeRowRules pins the padding rules both queue-fake families
// share: claim-epoch synthesis, last_attempt_at synthesis, retention
// zero-fills, and the #11159 fail-outcome widening.
func TestPadQueueFakeRowRules(t *testing.T) {
	row8 := []any{1, 2, 3, 4, 5, 6, 7, 8}
	got := PadQueueFakeRow(row8, 9)
	if len(got) != 9 {
		t.Fatalf("PadQueueFakeRow(8-wide, 9) width = %d, want 9", len(got))
	}
	if got[5] != int64(0) {
		t.Errorf("PadQueueFakeRow(8-wide, 9)[5] = %v, want synthesized int64(0) claim epoch", got[5])
	}

	row6 := []any{1, 2, 3, 4, 5, 6}
	got = PadQueueFakeRow(row6, 10)
	if len(got) != 10 {
		t.Fatalf("PadQueueFakeRow(6-wide, 10) width = %d, want 10", len(got))
	}

	row10 := []any{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	got = PadQueueFakeRow(row10, 11)
	if len(got) != 11 {
		t.Fatalf("PadQueueFakeRow(10-wide, 11) width = %d, want 11", len(got))
	}
	if got[9] != 9 {
		t.Errorf("PadQueueFakeRow(10-wide, 11)[9] = %v, want duplicated row[8] as last_attempt_at token", got[9])
	}

	row9 := []any{1, 2, 3, 4, 5, 6, 7, 8, 9}
	got = PadQueueFakeRow(row9, 10)
	if len(got) != 10 {
		t.Fatalf("PadQueueFakeRow(9-wide, 10) width = %d, want 10", len(got))
	}
	if got[9] != false {
		t.Errorf("PadQueueFakeRow(9-wide, 10)[9] = %v, want zero-filled delta_protected flag", got[9])
	}

	// #11184: 16-column reducer claim padding inserts replay_attempt_baseline
	// at index 5, leaves an explicit 16-wide row untouched, and returns an
	// unknown width unchanged so Scan reports the count mismatch.
	row15 := []any{0, 1, 2, 3, 4, int64(5), 6, 7, 8, 9, 10, 11, 12, 13, 14}
	got = PadQueueFakeRow(row15, 16)
	if len(got) != 16 || got[5] != int64(0) || got[6] != int64(5) {
		t.Fatalf("PadQueueFakeRow(15-wide, 16) = %#v, want 16-wide with int64(0) at [5]", got)
	}

	row16 := []any{0, 1, 2, 3, 4, int64(7), int64(5), 6, 7, 8, 9, 10, 11, 12, 13, 14}
	got = PadQueueFakeRow(row16, 16)
	if len(got) != 16 || got[5] != int64(7) {
		t.Fatalf("PadQueueFakeRow(16-wide, 16) = %#v, want explicit baseline int64(7) preserved", got)
	}

	row3 := []any{"a", "b", "c"}
	got = PadQueueFakeRow(row3, 16)
	if len(got) != 3 {
		t.Fatalf("PadQueueFakeRow(3-wide, 16) width = %d, want 3 unchanged", len(got))
	}

	// #11159: a single staged match count widens to the unflagged
	// dead-letter outcome triple, so older fail fixtures keep exercising
	// the behavior they were written for; a non-count single stages
	// unchanged so Scan still reports the mismatch.
	row1 := []any{int64(1)}
	got = PadQueueFakeRow(row1, 3)
	if len(got) != 3 || got[0] != int64(1) || got[1] != "dead_letter" || got[2] != false {
		t.Fatalf("PadQueueFakeRow(1-wide, 3) = %#v, want {1 dead_letter false}", got)
	}
	row1str := []any{"1"}
	if got = PadQueueFakeRow(row1str, 3); len(got) != 1 {
		t.Fatalf("PadQueueFakeRow(non-count 1-wide, 3) width = %d, want 1 unchanged", len(got))
	}

	// The widening needs both halves of its conjunction: a wider row for
	// three columns, and a lone count for any other width, both stay
	// unchanged so Scan still reports the mismatch.
	row2 := []any{int64(1), int64(2)}
	if got = PadQueueFakeRow(row2, 3); len(got) != 2 {
		t.Fatalf("PadQueueFakeRow(2-wide, 3) width = %d, want 2 unchanged", len(got))
	}
	if got = PadQueueFakeRow(row1, 5); len(got) != 1 {
		t.Fatalf("PadQueueFakeRow(1-wide, 5) width = %d, want 1 unchanged", len(got))
	}

	// Delta v2 row widenings: 3->6 target row, 5->6 overlay row, 4->5 active-gen row.
	if got = PadQueueFakeRow([]any{true, "sha-b", "sha-f"}, 6); len(got) != 6 || got[3] != false || got[4] != "" || got[5] != "" {
		t.Fatalf("PadQueueFakeRow(3-wide target, 6) = %#v, want 6-wide with false,\"\",\"\"", got)
	}
	if got = PadQueueFakeRow([]any{"s1", "g1", "sha-b", "sha-f", "[]"}, 6); len(got) != 6 || got[5] != false {
		t.Fatalf("PadQueueFakeRow(5-wide overlay, 6) = %#v, want 6-wide with false", got)
	}
	if got = PadQueueFakeRow([]any{"s1", "g1", true, "sha-b"}, 5); len(got) != 5 || got[4] != false {
		t.Fatalf("PadQueueFakeRow(4-wide active-gen, 5) = %#v, want 5-wide with false", got)
	}
	// Non-matching element types remain untouched so Scan catches schema mismatches.
	if got = PadQueueFakeRow([]any{"not-bool", "sha-b", "sha-f"}, 6); len(got) != 3 {
		t.Fatalf("PadQueueFakeRow(non-bool 3-wide, 6) width = %d, want 3 unchanged", len(got))
	}

	// Drift commit queries gained a trailing relative_path column: a lone
	// []byte payload widens with "", other lone values stay unchanged.
	if got = PadQueueFakeRow([]any{[]byte(`[]`)}, 2); len(got) != 2 || got[1] != "" {
		t.Fatalf("PadQueueFakeRow(bytes 1-wide, 2) = %#v, want 2-wide with \"\"", got)
	}
	if got = PadQueueFakeRow([]any{"not-bytes"}, 2); len(got) != 1 {
		t.Fatalf("PadQueueFakeRow(string 1-wide, 2) width = %d, want 1 unchanged", len(got))
	}
	if got = PadQueueFakeRow([]any{[]byte(`[]`), "keep"}, 2); len(got) != 2 || got[1] != "keep" {
		t.Fatalf("PadQueueFakeRow(bytes 2-wide, 2) = %#v, want explicit second column preserved", got)
	}
	if got = PadQueueFakeRow([]any{[]byte(`[]`)}, 5); len(got) != 1 {
		t.Fatalf("PadQueueFakeRow(bytes 1-wide, 5) width = %d, want 1 unchanged", len(got))
	}
}
