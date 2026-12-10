// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"
	"testing"
)

// TestSBOMAttachmentBatchQueryShape proves the batched scope predicates
// exist so CVE correlation can read by digest set and repository set in
// one call per anchor kind instead of looping per anchor (#12439).
func TestSBOMAttachmentBatchQueryShape(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"fact.payload->>'subject_digest' = ANY($13::text[])",
		"fact.payload->'repository_ids' ?| $14::text[]",
	} {
		if !strings.Contains(listSBOMAttestationAttachmentsQuery, want) {
			t.Fatalf("list query missing batch predicate %q:\n%s", want, listSBOMAttestationAttachmentsQuery)
		}
	}
	for _, want := range []string{
		"support.digest = ANY($9::text[])",
		"support.source_repository_ids && $10::text[]",
	} {
		if !strings.Contains(listContainerImageIdentitiesQuery, want) {
			t.Fatalf("container identity list query missing batch predicate %q:\n%s", want, listContainerImageIdentitiesQuery)
		}
	}
	if !(SBOMAttestationAttachmentFilter{SubjectDigests: []string{"sha256:x"}}).HasScope() {
		t.Fatal("SBOM filter with SubjectDigests must have scope")
	}
	if !(SBOMAttestationAttachmentFilter{RepositoryIDs: []string{"repo-1"}}).HasScope() {
		t.Fatal("SBOM filter with RepositoryIDs must have scope")
	}
	if !(ContainerImageIdentityFilter{Digests: []string{"sha256:x"}}).HasScope() {
		t.Fatal("container filter with Digests must have scope")
	}
	if !(ContainerImageIdentityFilter{SourceRepositoryIDs: []string{"repo-1"}}).HasScope() {
		t.Fatal("container filter with SourceRepositoryIDs must have scope")
	}
}

// TestSBOMMissingEvidencePushesRepositoryIntoActiveAttachments proves the
// active_attachments CTE is narrowed by the same repository, workload, and
// service anchors as active_images so it no longer scans attachment facts
// across all active scopes on every call (#12439). Grant overlap on $5 is
// unchanged.
func TestSBOMMissingEvidencePushesRepositoryIntoActiveAttachments(t *testing.T) {
	t.Parallel()
	start := strings.Index(sbomAttestationAttachmentMissingEvidenceQuery, "active_attachments AS (")
	if start < 0 {
		t.Fatalf("missing-evidence query has no active_attachments CTE:\n%s", sbomAttestationAttachmentMissingEvidenceQuery)
	}
	cte := sbomAttestationAttachmentMissingEvidenceQuery[start:]
	if end := strings.Index(cte, "\n)\nSELECT"); end >= 0 {
		cte = cte[:end]
	}
	for _, want := range []string{
		"fact.payload->'repository_ids' ? $2",
		"fact.payload->'workload_ids' ? $3",
		"fact.payload->'service_ids' ? $4",
		"fact.payload->'repository_ids' ?| $5::text[]",
	} {
		if !strings.Contains(cte, want) {
			t.Fatalf("active_attachments CTE missing pushdown %q:\n%s", want, cte)
		}
	}
}
