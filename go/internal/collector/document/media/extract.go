// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/preflight/media"
	"github.com/eshu-hq/eshu/go/internal/doctruth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/scope"

	"github.com/eshu-hq/eshu/go/internal/textutil"
)

const (
	formatMediaTranscript    = "media_transcript"
	incidentSourceTranscript = "transcript_chunk"
	documentTypeMedia        = "media"
	defaultMaxSectionChars   = 16 * 1024
)

// Extract preflights local media and emits source-neutral transcript facts.
func Extract(ctx context.Context, req Request) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sourceName := textutil.FirstNonEmpty(req.SourceName, req.SourceURI, req.ExternalID)
	preflight, err := media.Preflight(
		ctx,
		sourceName,
		bytes.NewReader(req.Body),
		int64(len(req.Body)),
		req.Options.Preflight,
	)
	sourceHash := hashBytes(req.Body)
	engineSourceName := safeSourceURI(sourceName)
	if engineSourceName == "" {
		engineSourceName = "media-source:" + hashText(sourceHash)
	}
	document := buildDocument(req, preflight, sourceHash)
	result := Result{Preflight: preflight, Document: document}
	if err != nil {
		document.SourceMetadata["transcript_status"] = "skipped"
		result.Document = document
		result.Envelopes = append(result.Envelopes, envelope(req, docs.DocumentFactKind, docs.DocumentStableID(document), document))
		return result, err
	}
	if skipPreflight(preflight) {
		document.SourceMetadata["transcript_status"] = skippedStatus(preflight)
		result.Document = document
		result.Envelopes = append(result.Envelopes, envelope(req, docs.DocumentFactKind, docs.DocumentStableID(document), document))
		return result, nil
	}
	if req.Engine == nil {
		return Result{}, fmt.Errorf("transcript engine is required after media preflight")
	}
	transcript, err := req.Engine.Transcribe(ctx, Media{
		SourceName:       engineSourceName,
		Format:           preflight.Format,
		DurationMillis:   preflight.DurationMillis,
		AudioStreamCount: preflight.AudioStreamCount,
		Body:             append([]byte(nil), req.Body...),
	})
	if errors.Is(err, ErrNoSpeech) {
		document.SourceMetadata["transcript_status"] = "no_speech"
		addWarnings(document.SourceMetadata, string(media.WarningTranscriptNoSpeech))
		result.Document = document
		result.Envelopes = append(result.Envelopes, envelope(req, docs.DocumentFactKind, docs.DocumentStableID(document), document))
		return result, nil
	}
	if err != nil {
		return Result{}, fmt.Errorf("transcribe media segments: %w", err)
	}
	transcriptSections := buildSections(req, document, transcript, sourceHash)
	sections := sectionPayloads(transcriptSections)
	if len(sections) == 0 {
		document.SourceMetadata["transcript_status"] = "no_text"
	} else {
		document.SourceMetadata["transcript_status"] = "completed"
	}
	document.SourceMetadata["transcript_segment_count"] = strconv.Itoa(len(sections))
	result.Document = document
	result.Sections = sections
	result.Envelopes = append(result.Envelopes, envelope(req, docs.DocumentFactKind, docs.DocumentStableID(document), document))
	for _, section := range sections {
		result.Envelopes = append(result.Envelopes, envelope(req, docs.SectionFactKind, docs.SectionStableID(section), section))
	}
	mentions, err := mentionEnvelopes(ctx, req, document, transcriptSections)
	if err != nil {
		return Result{}, err
	}
	result.Envelopes = append(result.Envelopes, mentions...)
	return result, nil
}

type transcriptSection struct {
	payload      docs.SectionPayload
	mentionHints []doctruth.MentionHint
	redacted     bool
}

func buildDocument(req Request, preflight media.Result, sourceHash string) docs.DocumentPayload {
	metadata := map[string]string{
		"format_family":               formatMediaTranscript,
		"incident_media_source_class": incidentSourceTranscript,
		"transcript_status":           "pending",
		"transcript_segment_count":    "0",
		"source_hash":                 sourceHash,
	}
	if preflight.Format != "" {
		metadata["media_format"] = preflight.Format
	}
	addPositiveInt64(metadata, "source_bytes", preflight.SourceBytes)
	addPositiveInt64(metadata, "duration_millis", preflight.DurationMillis)
	addPositiveInt(metadata, "audio_stream_count", preflight.AudioStreamCount)
	addPositiveInt(metadata, "external_reference_count", preflight.ExternalReferenceCount)
	addPositiveInt(metadata, "sensitive_value_count", preflight.SensitiveValueCount)
	addPositiveInt(metadata, "metadata_redaction_count", preflight.MetadataRedactionCount)
	addWarnings(metadata, warningClasses(preflight.Warnings)...)
	documentID, documentRedacted := safeIdentity(req.DocumentID, "doc:media")
	externalID, externalRedacted := safeIdentity(req.ExternalID, "media-source")
	canonicalURI, canonicalRedacted := safeCanonicalURI(req.CanonicalURI)
	identitySeed := textutil.FirstNonEmpty(req.SourceURI, req.SourceName, req.ExternalID, sourceHash)
	if documentID == "" {
		documentID = "doc:media:" + hashText(identitySeed)
		metadata["document_id_generated"] = "true"
	}
	if externalID == "" {
		externalID = "media-source:" + hashText(identitySeed)
		metadata["external_id_generated"] = "true"
	}
	revisionID := strings.TrimSpace(req.RevisionID)
	if revisionID == "" {
		revisionID = sourceHash
		metadata["revision_id_generated"] = "true"
	}
	if documentRedacted {
		metadata["document_id_redacted"] = "true"
	}
	if externalRedacted {
		metadata["external_id_redacted"] = "true"
	}
	if canonicalRedacted {
		metadata["canonical_uri_redacted"] = "true"
	}
	return docs.DocumentPayload{
		SourceID:       req.SourceID,
		DocumentID:     documentID,
		ExternalID:     externalID,
		RevisionID:     revisionID,
		CanonicalURI:   canonicalURI,
		Title:          req.Title,
		DocumentType:   documentTypeMedia,
		Format:         formatMediaTranscript,
		Language:       "en",
		SourceMetadata: metadata,
		ContentHash:    sourceHash,
	}
}

func buildSections(
	req Request,
	document docs.DocumentPayload,
	transcript EngineResult,
	sourceHash string,
) []transcriptSection {
	sections := make([]transcriptSection, 0, len(transcript.Segments))
	isValue, ownKeyword := valueSegments(transcript.Segments)
	for i, segment := range transcript.Segments {
		text := strings.TrimSpace(segment.Text)
		if text == "" || !hasValidTiming(segment) {
			continue
		}
		content, warnings, redacted := persistedContent(text, req.Options.MaxSectionChars, isValue[i], ownKeyword[i])
		excerptHash := hashText(content)
		textHash := hashText(text)
		if redacted {
			// A plain digest of a short spoken value confirms a guess at it.
			textHash = excerptHash
		}
		segmentID := textutil.FirstNonEmpty(cleanID(segment.SegmentID), strconv.Itoa(i+1))
		metadata := map[string]string{
			"format_family":               formatMediaTranscript,
			"incident_media_source_class": incidentSourceTranscript,
			"transcript_engine":           textutil.FirstNonEmpty(transcript.EngineName, "unknown"),
			"transcript_engine_version":   textutil.FirstNonEmpty(transcript.EngineVersion, "unknown"),
			"confidence_bucket":           confidenceBucket(segment.Confidence),
			"source_hash":                 sourceHash,
			"start_millis":                strconv.FormatInt(segment.StartMillis, 10),
			"end_millis":                  strconv.FormatInt(segment.EndMillis, 10),
			"segment_duration_millis":     strconv.FormatInt(segment.EndMillis-segment.StartMillis, 10),
		}
		if transcript.Language != "" {
			metadata["language"] = transcript.Language
		}
		if model := strings.TrimSpace(transcript.ModelName); model != "" {
			metadata["transcript_model"] = model
		}
		if digest := strings.TrimSpace(transcript.ModelDigest); digest != "" {
			metadata["transcript_model_digest"] = digest
		}
		if strings.TrimSpace(segment.SpeakerLabel) != "" {
			metadata["speaker_label_present"] = "true"
			metadata["speaker_label_hash"] = hashText(segment.SpeakerLabel)
		}
		if redacted {
			metadata["redacted"] = "true"
			metadata["redaction_class"] = string(media.WarningSensitiveValueRedacted)
		}
		if segment.Confidence > 0 && segment.Confidence < 0.50 {
			warnings = append(warnings, "transcript_low_confidence")
		}
		addWarnings(metadata, warnings...)
		sections = append(sections, transcriptSection{
			payload: docs.SectionPayload{
				DocumentID:       document.DocumentID,
				RevisionID:       document.RevisionID,
				SectionID:        "transcript:" + segmentID,
				SectionAnchor:    "transcript-" + segmentID,
				HeadingText:      "Transcript segment",
				OrdinalPath:      []int{len(sections) + 1},
				Content:          content,
				ContentFormat:    "text/plain",
				TextHash:         textHash,
				ExcerptHash:      excerptHash,
				SourceStartRef:   "time:" + formatMillis(segment.StartMillis),
				SourceEndRef:     "time:" + formatMillis(segment.EndMillis),
				SourceMetadata:   metadata,
				ContainsWarnings: len(metadata["warning"]) > 0,
			},
			mentionHints: safeMentionHints(segment.MentionHints),
			redacted:     redacted,
		})
	}
	return sections
}

func hasValidTiming(segment Segment) bool {
	return segment.StartMillis >= 0 && segment.EndMillis >= segment.StartMillis
}

func safeMentionHints(hints []doctruth.MentionHint) []doctruth.MentionHint {
	out := make([]doctruth.MentionHint, 0, len(hints))
	for _, hint := range hints {
		if containsSensitiveMarker(hint.Text) || isUnsafeSourcePath(hint.Text) {
			continue
		}
		out = append(out, hint)
	}
	return out
}

func sectionPayloads(sections []transcriptSection) []docs.SectionPayload {
	out := make([]docs.SectionPayload, 0, len(sections))
	for _, section := range sections {
		out = append(out, section.payload)
	}
	return out
}

func mentionEnvelopes(
	ctx context.Context,
	req Request,
	document docs.DocumentPayload,
	sections []transcriptSection,
) ([]facts.Envelope, error) {
	if len(req.Entities) == 0 && !hasMentionHints(sections) {
		return nil, nil
	}
	extractor := doctruth.NewExtractor(req.Entities, doctruth.Options{})
	var out []facts.Envelope
	for _, section := range sections {
		if section.redacted {
			continue
		}
		result, err := extractor.Extract(ctx, doctruth.SectionInput{
			ScopeID:        req.ScopeID,
			GenerationID:   req.GenerationID,
			SourceSystem:   textutil.FirstNonEmpty(req.SourceSystem, "documentation_media"),
			DocumentID:     document.DocumentID,
			RevisionID:     document.RevisionID,
			SectionID:      section.payload.SectionID,
			CanonicalURI:   document.CanonicalURI,
			ExcerptHash:    section.payload.ExcerptHash,
			SourceStartRef: section.payload.SourceStartRef,
			SourceEndRef:   section.payload.SourceEndRef,
			Text:           section.payload.Content,
			MentionHints:   section.mentionHints,
			ObservedAt:     req.ObservedAt,
			SourceMetadata: section.payload.SourceMetadata,
		})
		if err != nil {
			return nil, fmt.Errorf("extract transcript mentions for %s: %w", section.payload.SectionID, err)
		}
		for _, envelope := range result.Envelopes {
			if envelope.FactKind == docs.EntityMentionFactKind {
				out = append(out, envelope)
			}
		}
	}
	return out, nil
}

func hasMentionHints(sections []transcriptSection) bool {
	for _, section := range sections {
		if len(section.mentionHints) > 0 {
			return true
		}
	}
	return false
}

func skipPreflight(preflight media.Result) bool {
	return len(preflight.Warnings) > 0
}

func skippedStatus(preflight media.Result) string {
	for _, warning := range preflight.Warnings {
		if warning.Class == media.WarningTranscriptNoSpeech {
			return "no_speech"
		}
	}
	return "skipped"
}

// persistedContent returns the text to persist for one segment, its warning
// classes, and whether the text was withheld. isValue marks a segment that
// valueSegments placed in a keyword's window, which is withheld even though the
// segment has no marker of its own. hasKeyword is the keyword result that
// valueSegments already computed for the segment, so the text is not folded
// twice.
func persistedContent(text string, maxChars int, isValue, hasKeyword bool) (string, []string, bool) {
	warnings := []string{}
	if isValue || hasKeyword || containsSensitiveValuePattern(text) {
		return "[redacted]", []string{string(media.WarningSensitiveValueRedacted)}, true
	}
	if maxChars <= 0 {
		maxChars = defaultMaxSectionChars
	}
	runes := []rune(text)
	if len(runes) <= maxChars {
		return text, warnings, false
	}
	return strings.TrimSpace(string(runes[:maxChars])), []string{"partial_extraction"}, false
}

func envelope(req Request, kind string, key string, payload any) facts.Envelope {
	payloadMap, err := documentationPayloadMap(payload)
	if err != nil {
		payloadMap = map[string]any{"payload_error": err.Error()}
	}
	observedAt := req.ObservedAt
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	sourceSystem := textutil.FirstNonEmpty(req.SourceSystem, "documentation_media")
	sourceRecordID, _ := safeIdentity(textutil.FirstNonEmpty(req.SourceRecordID, req.ExternalID, key), "media-record")
	sourceURI := safeSourceURI(req.SourceURI)
	if strings.HasPrefix(sourceURI, "redacted:") {
		sourceRecordID = sourceURI
	}
	return facts.Envelope{
		FactID: facts.StableID("DocumentationMediaFact", map[string]any{
			"fact_kind":     kind,
			"stable_key":    key,
			"scope_id":      req.ScopeID,
			"generation_id": req.GenerationID,
		}),
		ScopeID:          req.ScopeID,
		GenerationID:     req.GenerationID,
		FactKind:         kind,
		StableFactKey:    key,
		SchemaVersion:    schemaVersion(kind),
		CollectorKind:    string(scope.CollectorDocumentation),
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       observedAt,
		Payload:          payloadMap,
		SourceRef: facts.Ref{
			SourceSystem:   sourceSystem,
			ScopeID:        req.ScopeID,
			GenerationID:   req.GenerationID,
			FactKey:        key,
			SourceURI:      sourceURI,
			SourceRecordID: sourceRecordID,
		},
	}
}

func documentationPayloadMap(payload any) (map[string]any, error) {
	switch value := payload.(type) {
	case docs.DocumentPayload:
		return docs.EncodeDocument(value)
	case docs.SectionPayload:
		return docs.EncodeSection(value)
	default:
		return nil, fmt.Errorf("unsupported media documentation payload type %T", payload)
	}
}

func schemaVersion(kind string) string {
	if kind == docs.SectionFactKind {
		return docs.SectionFactSchemaVersion
	}
	return docs.FactSchemaVersion
}

func warningClasses(warnings []media.Warning) []string {
	out := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning.Count > 0 {
			out = append(out, string(warning.Class))
		}
	}
	return out
}
