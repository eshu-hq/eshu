// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// explainBoundedFacts builds n evidence facts that each contribute one distinct
// value to every evidence-derived list the explain response carries.
func explainBoundedFacts(n int) []EvidenceFact {
	facts := make([]EvidenceFact, 0, n)
	for i := 0; i < n; i++ {
		facts = append(facts, EvidenceFact{
			FactID:   fmt.Sprintf("fact-%04d", i),
			FactKind: "vulnerability.advisory",
			Payload: map[string]any{
				"references":      []any{fmt.Sprintf("https://example.com/ref/%04d", i)},
				"relative_path":   fmt.Sprintf("svc/%04d/package-lock.json", i),
				"digest":          fmt.Sprintf("sha256:%04d", i),
				"image_ref":       fmt.Sprintf("registry/app:%04d", i),
				"workload_id":     fmt.Sprintf("workload-%04d", i),
				"deployment_id":   fmt.Sprintf("deployment-%04d", i),
				"service_id":      fmt.Sprintf("service-%04d", i),
				"environment":     fmt.Sprintf("env-%04d", i),
				"document_id":     fmt.Sprintf("sbom-%04d", i),
				"entity_ref":      fmt.Sprintf("entity-%04d", i),
				"owner_ref":       fmt.Sprintf("owner-%04d", i),
				"alert_id":        fmt.Sprintf("alert-%04d", i),
				"provider":        "github",
				"repository_id":   "repo-1",
				"dependency_path": []any{fmt.Sprintf("hop-%04d", i)},
			},
		})
	}
	return facts
}

func explainBoundedStrings(prefix string, n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("%s-%04d", prefix, i))
	}
	return out
}

// TestBuildExplanationCapsEvidenceDerivedLists proves every list that grows
// with the finding's evidence is cut to ExplanationListLimit, in a stable
// order, with the Truncated signal set.
func TestBuildExplanationCapsEvidenceDerivedLists(t *testing.T) {
	t.Parallel()

	total := ExplanationListLimit + 25
	finding := explainBuildTestRow().Finding
	finding.DependencyPath = explainBoundedStrings("dep", total)
	finding.MissingEvidence = explainBoundedStrings("gap", total)
	finding.Remediation = &packet.Remediation{
		Reason:          "upgrade",
		MissingEvidence: explainBoundedStrings("rem-gap", total),
	}
	for i := 0; i < total; i++ {
		finding.Remediation.PatchedVersionBranches = append(finding.Remediation.PatchedVersionBranches,
			packet.FixedVersionBranch{Version: fmt.Sprintf("1.%d.0", i), Source: "ghsa"})
		finding.Provenance.AdvisorySources = append(finding.Provenance.AdvisorySources,
			packet.AdvisorySource{Source: fmt.Sprintf("src-%04d", i), ReplacedBy: explainBoundedStrings("CVE", total)})
	}
	got := BuildExplanation(packet.ExplanationFilter{FindingID: "finding-1"},
		ExplanationRow{Finding: finding, EvidenceFacts: explainBoundedFacts(total)}, packet.ReadinessEnvelope{})

	if !got.Truncated {
		t.Fatal("Truncated = false, want true when lists exceed the cap")
	}
	lists := map[string]int{
		"evidence":                        len(got.Evidence),
		"advisory.references":             len(got.Advisory.References),
		"advisory.sources":                len(got.Advisory.Sources),
		"advisory.sources[0].replaced_by": len(got.Advisory.Sources[0].ReplacedBy),
		"anchors.manifest_paths":          len(got.Anchors.ManifestPaths),
		"anchors.lockfile_paths":          len(got.Anchors.LockfilePaths),
		"anchors.sbom_documents":          len(got.Anchors.SBOMDocuments),
		"anchors.image_digests":           len(got.Anchors.ImageDigests),
		"anchors.image_refs":              len(got.Anchors.ImageRefs),
		"anchors.workloads":               len(got.Anchors.Workloads),
		"anchors.deployments":             len(got.Anchors.Deployments),
		"anchors.services":                len(got.Anchors.Services),
		"anchors.environments":            len(got.Anchors.Environments),
		"anchors.catalog_entities":        len(got.Anchors.CatalogEntities),
		"anchors.catalog_owners":          len(got.Anchors.CatalogOwners),
		"anchors.provider_alerts":         len(got.Anchors.ProviderAlerts),
		"anchors.evidence_fact_ids":       len(got.Anchors.EvidenceFactIDs),
		"dependency_chain.path":           len(got.DependencyChain.Path),
		"missing_evidence":                len(got.MissingEvidence),
		"remediation.missing_evidence":    len(got.Remediation.MissingEvidence),
		"remediation.patched_branches":    len(got.Remediation.PatchedVersionBranches),
		"impact_path":                     len(got.Path),
		"impact_path.evidence_fact_ids":   maxHopFactIDs(got.Path),
		"impact_path.missing_evidence":    maxHopMissing(got.Path),
	}
	for name, n := range lists {
		if n > ExplanationListLimit {
			t.Errorf("%s len = %d, want <= %d", name, n, ExplanationListLimit)
		}
	}
	for _, name := range []string{
		"evidence", "advisory.references", "anchors.manifest_paths", "anchors.evidence_fact_ids",
		"remediation.patched_branches", "dependency_chain.path", "remediation.missing_evidence",
	} {
		if lists[name] != ExplanationListLimit {
			t.Errorf("%s len = %d, want exactly the cap %d", name, lists[name], ExplanationListLimit)
		}
	}
	if got.Evidence[0].FactID != "fact-0000" ||
		got.Evidence[ExplanationListLimit-1].FactID != fmt.Sprintf("fact-%04d", ExplanationListLimit-1) {
		t.Errorf("evidence not the stable fact-id prefix: first=%q last=%q",
			got.Evidence[0].FactID, got.Evidence[ExplanationListLimit-1].FactID)
	}
	// The remediation parent derives from the uncapped chain tail, not the cap.
	if want := fmt.Sprintf("dep-%04d", total-2); got.Remediation.ParentPackage != want {
		t.Errorf("ParentPackage = %q, want the uncapped chain parent %s", got.Remediation.ParentPackage, want)
	}
}

// TestBuildExplanationBelowCapIsNotTruncated proves the cap leaves ordinary
// responses and the Truncated signal untouched.
func TestBuildExplanationBelowCapIsNotTruncated(t *testing.T) {
	t.Parallel()

	got := BuildExplanation(packet.ExplanationFilter{FindingID: "finding-1"},
		explainBuildTestRow(), packet.ReadinessEnvelope{})
	if got.Truncated {
		t.Error("Truncated = true below the cap")
	}
}

func maxHopFactIDs(hops []packet.PathHop) int {
	most := 0
	for _, hop := range hops {
		most = max(most, len(hop.EvidenceFactIDs))
	}
	return most
}

func maxHopMissing(hops []packet.PathHop) int {
	most := 0
	for _, hop := range hops {
		most = max(most, len(hop.MissingEvidence))
	}
	return most
}

// evidenceFactRows serves n evidence rows in the loader's column order.
type evidenceFactRows struct {
	n, next int
}

func (r *evidenceFactRows) Next() bool { r.next++; return r.next <= r.n }

func (r *evidenceFactRows) Scan(dest ...any) error {
	*dest[0].(*string) = fmt.Sprintf("fact-%04d", r.next-1)
	*dest[1].(*string) = "vulnerability.advisory"
	*dest[2].(*sql.NullString) = sql.NullString{String: "osv", Valid: true}
	*dest[3].(*sql.NullString) = sql.NullString{String: "exact", Valid: true}
	*dest[4].(*sql.NullTime) = sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true}
	*dest[5].(*sql.NullString) = sql.NullString{}
	*dest[6].(*[]byte) = []byte(`{}`)
	return nil
}
func (r *evidenceFactRows) Err() error   { return nil }
func (r *evidenceFactRows) Close() error { return nil }

type evidenceFactQueryer struct {
	rows int
	args []any
}

func (q *evidenceFactQueryer) QueryContext(_ context.Context, _ string, args ...any) (db.Rows, error) {
	q.args = args
	return &evidenceFactRows{n: q.rows}, nil
}

// TestLoadEvidenceFactsIsSQLBounded proves the evidence fact read carries a
// real SQL LIMIT, returns at most the cap, and reports truncation when the
// store held more.
func TestLoadEvidenceFactsIsSQLBounded(t *testing.T) {
	t.Parallel()

	ids := explainBoundedStrings("fact", ExplanationListLimit+50)
	loaders := map[string]func(PostgresFindingStore) ([]EvidenceFact, bool, error){
		"authorized": func(s PostgresFindingStore) ([]EvidenceFact, bool, error) {
			return s.loadSupplyChainImpactAuthorizedEvidenceFacts(context.Background(), "finding-fact", ids)
		},
		"plain": func(s PostgresFindingStore) ([]EvidenceFact, bool, error) {
			return s.loadSupplyChainImpactEvidenceFacts(context.Background(), ids)
		},
	}
	for name, load := range loaders {
		q := &evidenceFactQueryer{rows: ExplanationListLimit + 1}
		facts, truncated, err := load(PostgresFindingStore{reader: q})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(facts) != ExplanationListLimit || !truncated {
			t.Errorf("%s: len=%d truncated=%v, want %d and true", name, len(facts), truncated, ExplanationListLimit)
		}
		if got := q.args[len(q.args)-1]; got != ExplanationListLimit+1 {
			t.Errorf("%s: SQL limit arg = %v, want %d (cap+1 detects truncation)", name, got, ExplanationListLimit+1)
		}

		q = &evidenceFactQueryer{rows: 3}
		facts, truncated, err = load(PostgresFindingStore{reader: q})
		if err != nil || len(facts) != 3 || truncated {
			t.Errorf("%s below cap: len=%d truncated=%v err=%v", name, len(facts), truncated, err)
		}
	}
}
