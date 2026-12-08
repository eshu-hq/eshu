// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

func TestDecodeFindingRowAndBuildFindingResultEOLAndHostAnchor(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"cve_id": "CVE-2017-5638",
		"advisory_id": "CVE-2017-5638",
		"impact_status": "affected_exact",
		"confidence": "cpe_exact",
		"observed_version": "2.3.30",
		"provenance": {
			"subject_kind": "ami",
			"subject_id": "ami-0legacy123",
			"host_instance_id": "i-0host1",
			"eol_risk": {
				"status": "eol",
				"cycle": "2.3",
				"eol_date": "2019-09-12",
				"maintenance_status": "eol",
				"product": "struts",
				"vendor": "apache",
				"reason": "Struts 2.3 reached end-of-life on 2019-09-12"
			}
		}
	}`)
	row, err := DecodeFindingRow("f-eol-1", "observed", payload)
	if err != nil {
		t.Fatalf("DecodeFindingRow() error = %v", err)
	}
	res := BuildFindingResult(&row)
	if res.SubjectKind != "ami" || res.SubjectID != "ami-0legacy123" || res.HostInstanceID != "i-0host1" {
		t.Fatalf("host/subject identity = (%q, %q, %q)", res.SubjectKind, res.SubjectID, res.HostInstanceID)
	}
	if res.EOLRisk == nil || res.EOLRisk.Status != "eol" || res.EOLRisk.EOLDate != "2019-09-12" || res.EOLRisk.Product != "struts" {
		t.Fatalf("EOLRisk = %+v, want eol struts", res.EOLRisk)
	}
}

func TestCanonicalFindingKeySQLIncludesConditionalNonDigestHostDiscriminator(t *testing.T) {
	t.Parallel()

	wantArm := "CASE WHEN COALESCE(fact.payload->>'subject_digest', '') = '' THEN NULLIF(CONCAT_WS(':', COALESCE(NULLIF(fact.payload->>'subject_id', ''), NULLIF(fact.payload->'provenance'->>'subject_id', ''), ''), COALESCE(NULLIF(fact.payload->>'host_instance_id', ''), NULLIF(fact.payload->'provenance'->>'host_instance_id', ''), '')), ':') END"
	if !strings.Contains(CanonicalFindingKeySQL, wantArm) {
		t.Fatalf("CanonicalFindingKeySQL missing non-digest host/subject discriminator arm:\n%s", CanonicalFindingKeySQL)
	}
}
