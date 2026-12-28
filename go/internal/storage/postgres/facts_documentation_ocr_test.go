// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

func TestFactStoreUpsertFactsPersistsOCRDocumentationFacts(t *testing.T) {
	t.Parallel()

	envelopes := ocrDocumentationEnvelopes(t)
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
	if got, want := db.execs[0].args[columnsPerFactRow+5], docs.SectionFactSchemaVersion; got != want {
		t.Fatalf("section schema_version arg = %q, want %q", got, want)
	}
	payloadJSON, ok := db.execs[0].args[columnsPerFactRow+16].([]byte)
	if !ok {
		t.Fatalf("section payload arg type = %T, want []byte", db.execs[0].args[columnsPerFactRow+16])
	}
	payload := string(payloadJSON)
	for _, want := range []string{"image_ocr", "bounds_x", "confidence_bucket", "Architecture dashboard"} {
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
	if got, want := section.Payload["content"], "Architecture dashboard"; got != want {
		t.Fatalf("loaded section content = %#v, want %#v", got, want)
	}
	if got, want := section.SourceRef.SourceURI, "docs/architecture.png"; got != want {
		t.Fatalf("loaded source URI = %q, want %q", got, want)
	}
	if sourceMetadata, ok := section.Payload["source_metadata"].(map[string]any); !ok || sourceMetadata["confidence_bucket"] != "high" {
		t.Fatalf("loaded section source_metadata = %#v, want confidence_bucket=high", section.Payload["source_metadata"])
	}
}

// ocrDocumentationEnvelopes builds the document and section envelopes the
// extracted document-import satellite emits for one OCR region, directly
// from the docs encoders: the shape its Extract produced in-tree before the
// satellite moved to eshu-hq/eshu-collector-document-import.
func ocrDocumentationEnvelopes(t *testing.T) []facts.Envelope {
	t.Helper()

	const (
		scopeID      = "doc-source:git:repo-ocr"
		generationID = "gen-ocr-1"
		sourceURI    = "docs/architecture.png"
		content      = "Architecture dashboard"
	)
	observedAt := time.Date(2026, time.June, 9, 12, 0, 0, 0, time.UTC)
	sourceHash := hashDocumentationText(content)
	document := docs.DocumentPayload{
		SourceID:     scopeID,
		DocumentID:   "doc:git:repo-ocr:docs/architecture.png",
		ExternalID:   sourceURI,
		RevisionID:   "rev-1",
		CanonicalURI: "git://repo-ocr/docs/architecture.png",
		Title:        "OCR fixture",
		DocumentType: "image",
		Format:       "image_ocr",
		Language:     "en",
		SourceMetadata: map[string]string{
			"format_family":               "image_ocr",
			"incident_media_source_class": "ocr_region",
			"ocr_status":                  "completed",
			"ocr_region_count":            "1",
			"source_hash":                 sourceHash,
		},
		ContentHash: sourceHash,
	}
	section := docs.SectionPayload{
		DocumentID:     document.DocumentID,
		RevisionID:     document.RevisionID,
		SectionID:      "ocr:title",
		SectionAnchor:  "ocr-region-title",
		HeadingText:    "OCR region",
		OrdinalPath:    []int{1},
		Content:        content,
		ContentFormat:  "text/plain",
		TextHash:       hashDocumentationText(content),
		ExcerptHash:    hashDocumentationText(content),
		SourceStartRef: "frame:0",
		SourceEndRef:   "frame:0",
		SourceMetadata: map[string]string{
			"format_family":               "image_ocr",
			"incident_media_source_class": "ocr_region",
			"ocr_engine":                  "synthetic-ocr",
			"ocr_engine_version":          "fixture",
			"confidence_bucket":           "high",
			"source_hash":                 sourceHash,
			"frame_index":                 "0",
			"bounds_x":                    "0.1000",
			"bounds_y":                    "0.2000",
			"bounds_width":                "0.7000",
			"bounds_height":               "0.1500",
			"language":                    "en",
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
		documentationEnvelope("DocumentationOCRFact", scopeID, generationID, sourceURI, observedAt,
			docs.DocumentFactKind, docs.DocumentStableID(document), docs.FactSchemaVersion, documentPayload),
		documentationEnvelope("DocumentationOCRFact", scopeID, generationID, sourceURI, observedAt,
			docs.SectionFactKind, docs.SectionStableID(section), docs.SectionFactSchemaVersion, sectionPayload),
	}
}

// documentationEnvelope wraps one encoded documentation payload the way the
// extracted documentation satellites wrap theirs: the fact ID hashes the
// stable key together with the scope and generation.
func documentationEnvelope(factType, scopeID, generationID, sourceURI string, observedAt time.Time,
	kind, stableKey, schemaVersion string, payload map[string]any,
) facts.Envelope {
	return facts.Envelope{
		FactID: facts.StableID(factType, map[string]any{
			"fact_kind":     kind,
			"stable_key":    stableKey,
			"scope_id":      scopeID,
			"generation_id": generationID,
		}),
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         kind,
		StableFactKey:    stableKey,
		SchemaVersion:    schemaVersion,
		CollectorKind:    string(scope.CollectorDocumentation),
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       observedAt,
		Payload:          payload,
		SourceRef: facts.Ref{
			SourceSystem:   "git",
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        stableKey,
			SourceURI:      sourceURI,
			SourceRecordID: sourceURI,
		},
	}
}

func hashDocumentationText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func factRowsFromEnvelopes(t *testing.T, envelopes []facts.Envelope) [][]any {
	t.Helper()

	rows := make([][]any, 0, len(envelopes))
	for _, envelope := range envelopes {
		payload, err := payloadstore.MarshalPayload(envelope.Payload)
		if err != nil {
			t.Fatalf("payloadstore.MarshalPayload() error = %v, want nil", err)
		}
		rows = append(rows, []any{
			envelope.FactID,
			envelope.ScopeID,
			envelope.GenerationID,
			envelope.FactKind,
			envelope.StableFactKey,
			envelope.SchemaVersion,
			envelope.CollectorKind,
			envelope.FencingToken,
			envelope.SourceConfidence,
			envelope.SourceRef.SourceSystem,
			envelope.SourceRef.FactKey,
			envelope.SourceRef.SourceURI,
			envelope.SourceRef.SourceRecordID,
			envelope.ObservedAt.UTC(),
			envelope.IsTombstone,
			payload,
		})
	}
	return rows
}
