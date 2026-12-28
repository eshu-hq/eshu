// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
)

func TestFactStoreUpsertFactsPersistsMediaTranscriptDocumentationFacts(t *testing.T) {
	t.Parallel()

	envelopes := mediaTranscriptDocumentationEnvelopes(t)
	db := &fakeExecQueryer{}
	store := NewFactStore(db)

	if err := store.UpsertFacts(context.Background(), envelopes); err != nil {
		t.Fatalf("UpsertFacts() error = %v, want nil", err)
	}

	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if got, want := len(db.execs[0].args), columnsPerFactRow*len(envelopes); got != want {
		t.Fatalf("arg count = %d, want %d", got, want)
	}
	if got, want := db.execs[0].args[3], docs.DocumentFactKind; got != want {
		t.Fatalf("first fact_kind arg = %q, want %q", got, want)
	}
	if got, want := db.execs[0].args[columnsPerFactRow+3], docs.SectionFactKind; got != want {
		t.Fatalf("second fact_kind arg = %q, want %q", got, want)
	}
	payloadJSON, ok := db.execs[0].args[columnsPerFactRow+16].([]byte)
	if !ok {
		t.Fatalf("section payload arg type = %T, want []byte", db.execs[0].args[columnsPerFactRow+16])
	}
	payload := string(payloadJSON)
	for _, want := range []string{"media_transcript", "transcript_chunk", "start_millis", "speaker_label_hash", "Restore the service"} {
		if !strings.Contains(payload, want) {
			t.Fatalf("section payload missing %q: %s", want, payload)
		}
	}

	db.queryResponses = []queueFakeRows{{rows: factRowsFromEnvelopes(t, envelopes)}}
	loaded, err := store.ListFactsByKind(context.Background(), envelopes[0].ScopeID, envelopes[0].GenerationID, []string{
		docs.DocumentFactKind,
		docs.SectionFactKind,
	})
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v, want nil", err)
	}
	if got, want := len(loaded), len(envelopes); got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	section := loaded[1]
	if got, want := section.FactKind, docs.SectionFactKind; got != want {
		t.Fatalf("loaded section FactKind = %q, want %q", got, want)
	}
	if got, want := section.Payload["source_start_ref"], "time:00:00:01.000"; got != want {
		t.Fatalf("loaded section source_start_ref = %#v, want %#v", got, want)
	}
	if got, want := section.SourceRef.SourceURI, "docs/incident.wav"; got != want {
		t.Fatalf("loaded source URI = %q, want %q", got, want)
	}
	if sourceMetadata, ok := section.Payload["source_metadata"].(map[string]any); !ok ||
		sourceMetadata["format_family"] != "media_transcript" ||
		sourceMetadata["incident_media_source_class"] != "transcript_chunk" ||
		sourceMetadata["confidence_bucket"] != "high" {
		t.Fatalf("loaded section source_metadata = %#v, want media transcript metadata", section.Payload["source_metadata"])
	}
}

// mediaTranscriptDocumentationEnvelopes builds the document and section
// envelopes the extracted media-import satellite emits for one transcript
// segment, directly from the docs encoders: the shape its Extract produced
// in-tree before the satellite moved to
// eshu-hq/eshu-collector-media-import.
func mediaTranscriptDocumentationEnvelopes(t *testing.T) []facts.Envelope {
	t.Helper()

	const (
		scopeID      = "doc-source:git:repo-media"
		generationID = "gen-media-1"
		sourceURI    = "docs/incident.wav"
		content      = "Restore the service from the runbook."
	)
	observedAt := time.Date(2026, time.June, 9, 12, 0, 0, 0, time.UTC)
	sourceHash := hashDocumentationText(content)
	document := docs.DocumentPayload{
		SourceID:     scopeID,
		DocumentID:   "doc:git:repo-media:docs/incident.wav",
		ExternalID:   sourceURI,
		RevisionID:   "rev-1",
		CanonicalURI: "git://repo-media/docs/incident.wav",
		Title:        "Transcript fixture",
		DocumentType: "media",
		Format:       "media_transcript",
		Language:     "en",
		SourceMetadata: map[string]string{
			"format_family":               "media_transcript",
			"incident_media_source_class": "transcript_chunk",
			"transcript_status":           "completed",
			"transcript_segment_count":    "1",
			"source_hash":                 sourceHash,
		},
		ContentHash: sourceHash,
	}
	section := docs.SectionPayload{
		DocumentID:     document.DocumentID,
		RevisionID:     document.RevisionID,
		SectionID:      "transcript:restore",
		SectionAnchor:  "transcript-restore",
		HeadingText:    "Transcript segment",
		OrdinalPath:    []int{1},
		Content:        content,
		ContentFormat:  "text/plain",
		TextHash:       hashDocumentationText(content),
		ExcerptHash:    hashDocumentationText(content),
		SourceStartRef: "time:00:00:01.000",
		SourceEndRef:   "time:00:00:02.500",
		SourceMetadata: map[string]string{
			"format_family":               "media_transcript",
			"incident_media_source_class": "transcript_chunk",
			"transcript_engine":           "synthetic-transcript",
			"transcript_engine_version":   "fixture",
			"confidence_bucket":           "high",
			"source_hash":                 sourceHash,
			"start_millis":                "1000",
			"end_millis":                  "2500",
			"segment_duration_millis":     "1500",
			"language":                    "en",
			"speaker_label_present":       "true",
			"speaker_label_hash":          hashDocumentationText("speaker-a"),
		},
	}

	documentPayload, err := docs.EncodeDocument(document)
	if err != nil {
		t.Fatalf("docs.EncodeDocument() error = %v, want nil", err)
	}
	sectionPayload, err := docs.EncodeSection(section)
	if err != nil {
		t.Fatalf("docs.EncodeSection() error = %v, want nil", err)
	}
	return []facts.Envelope{
		documentationEnvelope("DocumentationMediaFact", scopeID, generationID, sourceURI, observedAt,
			docs.DocumentFactKind, docs.DocumentStableID(document), docs.FactSchemaVersion, documentPayload),
		documentationEnvelope("DocumentationMediaFact", scopeID, generationID, sourceURI, observedAt,
			docs.SectionFactKind, docs.SectionStableID(section), docs.SectionFactSchemaVersion, sectionPayload),
	}
}
