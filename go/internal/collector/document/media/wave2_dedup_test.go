// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package media

import (
	"testing"
	"time"
)

// TestEnvelopeSourceSystemFallsBackToMediaDefault pins the Wave 2 migration of
// envelope to textutil.FirstNonEmpty: a blank source system resolves to the
// media default, and a padded value is trimmed.
func TestEnvelopeSourceSystemFallsBackToMediaDefault(t *testing.T) {
	t.Parallel()

	base := Request{
		ScopeID:      "scope",
		GenerationID: "gen",
		ObservedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		ExternalID:   "ext-1",
	}

	env := envelope(base, "media_fact", "key", map[string]any{"ok": true})
	if got := env.SourceRef.SourceSystem; got != "documentation_media" {
		t.Fatalf("SourceSystem = %q, want the media default", got)
	}

	padded := base
	padded.SourceSystem = "  custom-system  "
	env = envelope(padded, "media_fact", "key", map[string]any{"ok": true})
	if got := env.SourceRef.SourceSystem; got != "custom-system" {
		t.Fatalf("SourceSystem = %q, want the trimmed caller value", got)
	}
}

// TestEnvelopeSourceRecordIDPrefersRecordIDOverExternalID pins the precedence
// half of the same migration: the record ID wins over the external ID, which
// wins over the envelope key, with whitespace trimmed throughout.
func TestEnvelopeSourceRecordIDPrefersRecordIDOverExternalID(t *testing.T) {
	t.Parallel()

	base := Request{
		ScopeID:      "scope",
		GenerationID: "gen",
		ObservedAt:   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}

	withRecord := base
	withRecord.SourceRecordID = "  rec-9  "
	withRecord.ExternalID = "ext-1"
	env := envelope(withRecord, "media_fact", "key", map[string]any{"ok": true})
	if got := env.SourceRef.SourceRecordID; got != "rec-9" {
		t.Fatalf("SourceRecordID = %q, want the trimmed record ID", got)
	}

	fallback := base
	fallback.ExternalID = "  ext-2  "
	env = envelope(fallback, "media_fact", "fallback-key", map[string]any{"ok": true})
	if got := env.SourceRef.SourceRecordID; got != "ext-2" {
		t.Fatalf("SourceRecordID = %q, want the external ID fallback", got)
	}
}
