// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagination

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestRelationshipEdgeCursorRoundTrip(t *testing.T) {
	t.Parallel()

	for _, want := range []RelationshipEdgeCursor{
		{
			Verb:        "DEPENDS_ON",
			SourceTool:  "terraform",
			SourceLabel: "Repository",
			SourceKey:   "repository:alpha",
			TargetKey:   "repository:beta",
		},
		{
			Verb:        "DEPENDS_ON",
			SourceTool:  "terraform",
			SourceLabel: "Repository",
			SourceNull:  true,
			TargetKey:   "repository:beta",
		},
		{
			Verb:        "DEPENDS_ON",
			SourceTool:  "terraform",
			SourceLabel: "Repository",
			SourceNull:  true,
		},
	} {
		token, err := EncodeRelationshipEdgeCursor(want)
		if err != nil {
			t.Fatalf("EncodeRelationshipEdgeCursor(%+v) error = %v", want, err)
		}
		got, err := DecodeRelationshipEdgeCursor(token, "DEPENDS_ON", "terraform", []string{"Repository", "Workload"})
		if err != nil {
			t.Fatalf("DecodeRelationshipEdgeCursor(%+v) error = %v", want, err)
		}
		if got != want {
			t.Fatalf("decoded cursor = %+v, want %+v", got, want)
		}
	}

	if _, err := EncodeRelationshipEdgeCursor(RelationshipEdgeCursor{
		Verb:        "DEPENDS_ON",
		SourceLabel: "Repository",
		SourceKey:   "repo:a",
		SourceNull:  true,
		TargetKey:   "repo:b",
	}); !errors.Is(err, ErrInvalidRelationshipEdgeCursor) {
		t.Fatalf("EncodeRelationshipEdgeCursor(source_null with non-empty source_key) err = %v, want ErrInvalidRelationshipEdgeCursor", err)
	}
}

func TestDecodeRelationshipEdgeCursorRejectsMalformedAndMismatchedTokens(t *testing.T) {
	t.Parallel()

	encode := func(raw string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(raw))
	}
	validToken, err := EncodeRelationshipEdgeCursor(RelationshipEdgeCursor{
		Verb:        "DEPENDS_ON",
		SourceTool:  "terraform",
		SourceLabel: "Repository",
		SourceKey:   "repo:a",
		TargetKey:   "repo:b",
	})
	if err != nil {
		t.Fatalf("EncodeRelationshipEdgeCursor() error = %v", err)
	}

	cases := []struct {
		name  string
		token string
	}{
		{name: "empty", token: ""},
		{name: "whitespace", token: "   "},
		{name: "padded token", token: validToken + "="},
		{name: "surrounding whitespace", token: " " + validToken + " "},
		{name: "invalid base64", token: "!!!not-base64!!!"},
		{name: "empty json", token: encode("{}")},
		{name: "non-json", token: encode("not-json")},
		{name: "unknown field", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Repository","source_key":"a","target_key":"b","extra":1}`)},
		{name: "trailing json", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Repository","source_key":"a","target_key":"b"}{}`)},
		{name: "wrong version", token: encode(`{"v":2,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Repository","source_key":"a","target_key":"b"}`)},
		{name: "verb mismatch", token: encode(`{"v":1,"verb":"CALLS","source_tool":"terraform","source_label":"Repository","source_key":"a","target_key":"b"}`)},
		{name: "source_tool mismatch", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"helm","source_label":"Repository","source_key":"a","target_key":"b"}`)},
		{name: "source_label disallowed", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Function","source_key":"a","target_key":"b"}`)},
		{name: "missing source_key", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Repository","target_key":"b"}`)},
		{name: "missing target_key", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Repository","source_key":"a"}`)},
		{name: "both keys empty", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Repository","source_key":"","target_key":""}`)},
		{name: "source_null with non-empty source_key", token: encode(`{"v":1,"verb":"DEPENDS_ON","source_tool":"terraform","source_label":"Repository","source_key":"a","source_null":true,"target_key":"b"}`)},
		{name: "oversized", token: strings.Repeat("a", relationshipEdgeCursorMaxLength+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeRelationshipEdgeCursor(tc.token, "DEPENDS_ON", "terraform", []string{"Repository", "Workload"})
			if !errors.Is(err, ErrInvalidRelationshipEdgeCursor) {
				t.Fatalf("DecodeRelationshipEdgeCursor(%q) error = %v, want ErrInvalidRelationshipEdgeCursor", tc.name, err)
			}
		})
	}
}
