// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import "github.com/eshu-hq/eshu/go/internal/contract/truth"

// Canonical projects one relationship EvidenceFact into the unified
// truth.Evidence record.
func (f EvidenceFact) Canonical() truth.Evidence {
	citation := truth.Citation{
		ContentHash: detailsString(f.Details, "content_hash"),
		CommitSHA:   detailsString(f.Details, "commit_sha"),
		StartLine:   detailsInt(f.Details, "start_line"),
		EndLine:     detailsInt(f.Details, "end_line"),
		ByteOffset:  detailsInt(f.Details, "byte_offset"),
		ByteLength:  detailsInt(f.Details, "byte_length"),
	}
	if path := detailsString(f.Details, "path"); path != "" && f.SourceRepoID != "" {
		citation.RepoID = f.SourceRepoID
		citation.RelativePath = path
	} else if f.SourceEntityID != "" {
		citation.EntityID = f.SourceEntityID
	} else if f.SourceRepoID != "" {
		citation.EntityID = f.SourceRepoID
	}

	return truth.Evidence{
		Kind:       string(f.EvidenceKind),
		Confidence: clampEvidenceConfidence(f.Confidence),
		Citation:   citation,
		Provenance: truth.Provenance{
			Basis:     truth.ProvenanceBasisSourceContent,
			Rationale: f.Rationale,
			Source:    detailsString(f.Details, "extractor"),
		},
	}
}

func clampEvidenceConfidence(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func detailsString(details map[string]any, key string) string {
	if details == nil {
		return ""
	}
	value, _ := details[key].(string)
	return value
}

func detailsInt(details map[string]any, key string) int {
	if details == nil {
		return 0
	}
	switch typed := details[key].(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}
