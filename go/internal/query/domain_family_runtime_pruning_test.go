// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var runtimeFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?\b`)

// TestRuntimeReadersDomainFamilyPruningMatchesFactKind is the #12920/#11944
// fail-closed 1:1 scan-to-predicate drift guard for SBOM attestation
// attachments/aggregates, SSM host inventory facts, and container image
// candidate explanation readers in package query.
func TestRuntimeReadersDomainFamilyPruningMatchesFactKind(t *testing.T) {
	t.Parallel()

	ssmAllSQL, _ := buildSSMHostActiveFactsSQL(ssmHostInventoryFilter{AllScopes: true, Limit: 10})
	ssmPlatformOnlySQL, _ := buildSSMHostActiveFactsSQL(ssmHostInventoryFilter{
		AllScopes:        false,
		AllowedScopeIDs:  []string{"scope:ssm"},
		SkipApplications: true,
		Limit:            10,
	})

	cases := []struct {
		name      string
		query     string
		qualifier string
		kinds     []string
		wantFam   facts.DomainFamily
	}{
		{
			name:      "listSBOMAttestationAttachmentsQuery",
			query:     listSBOMAttestationAttachmentsQuery,
			qualifier: "fact",
			kinds:     []string{sbomAttestationAttachmentFactKind},
			wantFam:   facts.DomainFamilyReducerDerived,
		},
		{
			name:      "sbomAttestationAttachmentMissingEvidenceQuery",
			query:     sbomAttestationAttachmentMissingEvidenceQuery,
			qualifier: "fact",
			kinds:     []string{sbomAttestationAttachmentFactKind},
			wantFam:   facts.DomainFamilyReducerDerived,
		},
		{
			name:      "sbomAttestationAttachmentAggregateRollupQuery",
			query:     sbomAttestationAttachmentAggregateRollupQuery,
			qualifier: "fact",
			kinds:     []string{sbomAttestationAttachmentFactKind},
			wantFam:   facts.DomainFamilyReducerDerived,
		},
		{
			name:      "sbomAttestationAttachmentInventoryQueryTemplate",
			query:     sbomAttestationAttachmentInventoryQueryTemplate,
			qualifier: "fact",
			kinds:     []string{sbomAttestationAttachmentFactKind},
			wantFam:   facts.DomainFamilyReducerDerived,
		},
		{
			name:      "buildSSMHostActiveFactsSQL_all",
			query:     ssmAllSQL,
			qualifier: "fact_records",
			kinds:     []string{"aws_ssm_host_application", "aws_ssm_host_platform"},
			wantFam:   facts.DomainFamilyCloudInfra,
		},
		{
			name:      "buildSSMHostActiveFactsSQL_platform_only",
			query:     ssmPlatformOnlySQL,
			qualifier: "fact_records",
			kinds:     []string{"aws_ssm_host_platform"},
			wantFam:   facts.DomainFamilyCloudInfra,
		},
		{
			name:      "explainContainerImageCandidateQuery",
			query:     explainContainerImageCandidateQuery,
			qualifier: "fact",
			kinds:     []string{"oci_registry.warning"},
			wantFam:   facts.DomainFamilyKubernetesRuntime,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, kind := range tc.kinds {
				family, err := facts.DomainFamilyForFactKind(kind)
				if err != nil {
					t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
				}
				if family != string(tc.wantFam) {
					t.Fatalf("kind %q maps to %q, want %q", kind, family, tc.wantFam)
				}
			}
			matches := runtimeFactRecordsScanRE.FindAllStringSubmatchIndex(tc.query, -1)
			if len(matches) != 1 {
				t.Fatalf("%s: fact_records scan count = %d, want 1", tc.name, len(matches))
			}
			window := tc.query[matches[0][0]:]
			predicate := tc.qualifier + ".domain_family = '" + string(tc.wantFam) + "'"
			if got := strings.Count(window, predicate); got != 1 {
				t.Errorf("%s: predicate %q count in bounded window = %d, want 1", tc.name, predicate, got)
			}
		})
	}
}
