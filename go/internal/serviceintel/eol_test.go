// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceintel

import (
	"testing"
)

func TestComposeSurfacesSupplyChainEOLRisksAndLimitations(t *testing.T) {
	t.Parallel()

	subject := ReportSubject{ServiceName: "legacy-checkout", ServiceID: "svc:legacy", RepoID: "repo:legacy"}
	scSec := FromSupplyChainInventory(map[string]any{
		"count": 1,
		"eol_risks": []any{
			map[string]any{
				"status":             "eol",
				"cycle":              "2",
				"eol_date":           "2013-07-31",
				"maintenance_status": "unmaintained",
				"product":            "seam",
				"vendor":             "redhat",
				"reason":             "JBoss Seam 2.x is unmaintained (EOL 2013-07-31)",
				"snapshot_date":      "2026-12-07",
				"snapshot_age_days":  0,
				"stale":              false,
			},
		},
	}, subject, freshExactTruth("supply_chain.impact_findings.aggregate"))
	if scSec.Summary == "" {
		t.Fatalf("scSec.Summary = empty, want summary populated when count > 0")
	}

	in := fullInput()
	for i := range in.Sections {
		if in.Sections[i].Kind == SectionSupplyChain {
			in.Sections[i] = scSec
		}
	}
	report := Compose(in)
	if len(report.EOLRisks) != 1 || report.EOLRisks[0].Product != "seam" || report.EOLRisks[0].EOLDate != "2013-07-31" || report.EOLRisks[0].SnapshotDate != "2026-12-07" {
		t.Fatalf("report.EOLRisks = %+v, want seam eol with snapshot metadata", report.EOLRisks)
	}
}

func TestFromSupplyChainInventoryStandaloneEOLOnlyPopulatesSummary(t *testing.T) {
	t.Parallel()

	subject := ReportSubject{ServiceName: "legacy-eol-only", ServiceID: "svc:eol-only", RepoID: "repo:eol-only"}
	scSec := FromSupplyChainInventory(map[string]any{
		"count": 0,
		"eol_risks": []any{
			map[string]any{
				"status":             "eol",
				"cycle":              "8",
				"eol_date":           "2026-03-31",
				"maintenance_status": "eol",
				"product":            "java",
				"vendor":             "oracle",
				"reason":             "Java 8 reached EOL",
			},
		},
	}, subject, freshExactTruth("supply_chain.impact_findings.aggregate"))
	if scSec.NoEvidence {
		t.Fatalf("scSec.NoEvidence = true, want false for standalone EOL-only workload")
	}
	if scSec.Summary == "" {
		t.Fatalf("scSec.Summary = empty, want non-empty summary when count == 0 && len(eolRisks) > 0")
	}
}
