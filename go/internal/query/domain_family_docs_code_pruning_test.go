// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"os"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
)

// Wave 45B (#12920/#11944) 1:1 scan-to-predicate drift guards for the
// documentation, content-reader, repository, and semantic-evidence readers
// in this package. Every fact_kind named here was verified against
// facts.DomainFamilyForFactKind; a mapping change must fail this test
// before it can silently false-prune a reader.

func requireFamily(t *testing.T, kind string, want facts.DomainFamily) {
	t.Helper()
	got, err := facts.DomainFamilyForFactKind(kind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
	}
	if got != string(want) {
		t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q", kind, got, want)
	}
}

func requirePrunedScans(t *testing.T, name, sql, predicate string) {
	t.Helper()
	scans := strings.Count(sql, "FROM fact_records")
	if scans == 0 {
		t.Fatalf("%s: no fact_records scan in:\n%s", name, sql)
	}
	if got := strings.Count(sql, predicate); got != scans {
		t.Errorf("%s: %q count = %d, want %d (one per fact_records scan):\n%s", name, predicate, got, scans, sql)
	}
}

func TestDocsCodePruningKindFamilies(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{
		docs.SourceFactKind, docs.DocumentFactKind, docs.SectionFactKind,
		docs.LinkFactKind, docs.EntityMentionFactKind, docs.ClaimCandidateFactKind,
		docs.FindingFactKind, docs.EvidencePacketFactKind,
		semantic.SemanticDocumentationObservationFactKind,
	} {
		requireFamily(t, kind, facts.DomainFamilyDocumentation)
	}
	requireFamily(t, semantic.SemanticCodeHintFactKind, facts.DomainFamilyCode)
	requireFamily(t, "file", facts.DomainFamilyCode)
	requireFamily(t, "repository", facts.DomainFamilyCode)
	requireFamily(t, "reducer_workload_identity", facts.DomainFamilyReducerDerived)
	requireFamily(t, "reducer_platform_materialization", facts.DomainFamilyReducerDerived)
}

const docsPrunePredicate = "fact_records.domain_family = 'documentation'"

func TestDocsCodePruningDocumentationBuilders(t *testing.T) {
	t.Parallel()

	totalSQL, _ := buildDocumentationFindingAggregateTotalSQL(DocumentationFindingAggregateFilter{})
	requirePrunedScans(t, "findingAggregateTotal", totalSQL, docsPrunePredicate)
	groupSQL, _ := buildDocumentationFindingAggregateGroupSQL(DocumentationFindingAggregateFilter{}, "fact_records.payload->>'status'")
	requirePrunedScans(t, "findingAggregateGroup", groupSQL, docsPrunePredicate)
	invSQL, _ := buildDocumentationFindingInventorySQL(DocumentationFindingAggregateFilter{}, "fact_records.payload->>'status'", 10, 0)
	requirePrunedScans(t, "findingInventory", invSQL, docsPrunePredicate)

	byFinding, _ := buildDocumentationEvidencePacketByFindingSQL(documentationEvidencePacketFilter{FindingID: "f-1"})
	requirePrunedScans(t, "packetByFinding", byFinding, docsPrunePredicate)
	byPacket, _ := buildDocumentationEvidencePacketByPacketSQL(documentationEvidencePacketFreshnessFilter{PacketID: "p-1"})
	requirePrunedScans(t, "packetByPacket", byPacket, docsPrunePredicate)

	findingsSQL, _ := buildDocumentationFindingsSQL(documentationFindingFilter{Limit: 10})
	requirePrunedScans(t, "findings", findingsSQL, docsPrunePredicate)

	sourceOnlySQL, _ := buildDocumentationSourceOnlySQL(documentationFindingFilter{ScopeID: "scope:1"})
	requirePrunedScans(t, "sourceOnly", sourceOnlySQL, "fact.domain_family = 'documentation'")

	targetSQL, _ := buildDocumentationTargetFactsSQL(documentationFindingFilter{Repository: "repository:r_1", Limit: 10})
	requirePrunedScans(t, "targetFacts", targetSQL, docsPrunePredicate)
}

func TestDocsCodePruningDocumentationFactsBranches(t *testing.T) {
	t.Parallel()

	srcSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{FactKind: docs.SourceFactKind, Limit: 10})
	if !strings.Contains(srcSQL, docsPrunePredicate) {
		t.Errorf("source literal branch missing %q:\n%s", docsPrunePredicate, srcSQL)
	}
	defSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{ScopeID: "scope:1", Limit: 10})
	if !strings.Contains(defSQL, docsPrunePredicate) {
		t.Errorf("collected IN branch missing %q:\n%s", docsPrunePredicate, defSQL)
	}
	litSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{
		FactKind: docs.DocumentFactKind, Repository: "repository:r_12345678", Limit: 10,
	})
	if !strings.Contains(litSQL, docsPrunePredicate) {
		t.Errorf("literal collected branch missing %q:\n%s", docsPrunePredicate, litSQL)
	}
	hintSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{
		FactKind: semantic.SemanticCodeHintFactKind, ScopeID: "scope:1", Limit: 10,
	})
	if !strings.Contains(hintSQL, "fact_records.domain_family = 'code'") {
		t.Errorf("parameterized code_hint branch missing code predicate:\n%s", hintSQL)
	}
	if strings.Contains(hintSQL, docsPrunePredicate) {
		t.Errorf("parameterized code_hint branch false-pruned to documentation:\n%s", hintSQL)
	}
	paramDocSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{
		FactKind: docs.SectionFactKind, ScopeID: "scope:1", Limit: 10,
	})
	if !strings.Contains(paramDocSQL, docsPrunePredicate) {
		t.Errorf("parameterized section branch missing %q:\n%s", docsPrunePredicate, paramDocSQL)
	}
	unknownSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{
		FactKind: "no_such_fact_kind", ScopeID: "scope:1", Limit: 10,
	})
	if strings.Contains(unknownSQL, "domain_family") {
		t.Errorf("unmapped parameterized kind must stay unpruned:\n%s", unknownSQL)
	}
	unionSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{
		Repository: "repository:r_12345678", Limit: 10,
	})
	requirePrunedScans(t, "factsTargetUnion", unionSQL, docsPrunePredicate)
	lateralSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{Query: "runbook", Limit: 3})
	if !strings.Contains(lateralSQL, "CROSS JOIN LATERAL") {
		t.Fatalf("expected fleet lateral shape:\n%s", lateralSQL)
	}
	requirePrunedScans(t, "factsFleetLateral", lateralSQL, docsPrunePredicate)
	metaSQL, _ := buildDocumentationFactsSQL(documentationFactFilter{SpaceKey: "OPS", ScopeID: "scope:1", Limit: 10})
	if !strings.Contains(metaSQL, "doc.domain_family = 'documentation'") {
		t.Errorf("space_key EXISTS(doc) scan missing doc predicate:\n%s", metaSQL)
	}
	metaSQL2, _ := buildDocumentationFactsSQL(documentationFactFilter{DocumentClass: "runbook", ScopeID: "scope:1", Limit: 10})
	if !strings.Contains(metaSQL2, "doc.domain_family = 'documentation'") {
		t.Errorf("document_class EXISTS(doc) scan missing doc predicate:\n%s", metaSQL2)
	}
}

// TestDocsCodePruningFleetLateralStaysOpen pins the deliberate skip for
// buildDocumentationFactsFleetLateralSQL in documentation_repository_scope.go:
// the helper renders caller-supplied clauses and adds no kind or family
// predicate of its own. Its only caller (buildDocumentationFactsSQL) supplies
// the closed fact_kind + domain_family clauses proved above.
func TestDocsCodePruningFleetLateralStaysOpen(t *testing.T) {
	t.Parallel()
	sql, _ := buildDocumentationFactsFleetLateralSQL([]string{"fact_records.is_tombstone = FALSE"}, nil, 10, 0)
	if strings.Contains(sql, "domain_family") {
		t.Errorf("fleet lateral helper gained its own domain_family predicate; pruning belongs to the clause-owning caller:\n%s", sql)
	}
}

func TestDocsCodePruningSemanticEvidencePerKind(t *testing.T) {
	t.Parallel()

	hintSQL, _ := buildSemanticEvidenceSQL(semanticEvidenceFilter{
		FactKind: semantic.SemanticCodeHintFactKind, Limit: 10,
	})
	requirePrunedScans(t, "semanticCodeHint", hintSQL, "fact_records.domain_family = 'code'")
	if strings.Contains(hintSQL, docsPrunePredicate) {
		t.Errorf("code_hint read false-pruned to documentation:\n%s", hintSQL)
	}

	obsSQL, _ := buildSemanticEvidenceSQL(semanticEvidenceFilter{
		FactKind: semantic.SemanticDocumentationObservationFactKind, Limit: 10,
	})
	requirePrunedScans(t, "semanticDocObservation", obsSQL, docsPrunePredicate)
	if strings.Contains(obsSQL, "fact_records.domain_family = 'code'") {
		t.Errorf("documentation observation read false-pruned to code:\n%s", obsSQL)
	}

	unknownSQL, _ := buildSemanticEvidenceSQL(semanticEvidenceFilter{
		FactKind: "no_such_fact_kind", Limit: 10,
	})
	if strings.Contains(unknownSQL, "domain_family") {
		t.Errorf("unmapped semantic kind must stay unpruned:\n%s", unknownSQL)
	}
}

// TestDocsCodePruningInlineAndConstScans covers the readers whose SQL is a
// package const or an inline literal rather than a builder: the shipped text
// itself is the drift surface.
func TestDocsCodePruningInlineAndConstScans(t *testing.T) {
	t.Parallel()

	if !strings.Contains(repositoryWorkloadNamesSQL, "repo.domain_family = 'code'") {
		t.Errorf("repositoryWorkloadNamesSQL missing repo code predicate:\n%s", repositoryWorkloadNamesSQL)
	}
	if !strings.Contains(repositoryWorkloadNamesSQL, "wid.domain_family = 'reducer_derived'") {
		t.Errorf("repositoryWorkloadNamesSQL missing wid reducer_derived predicate:\n%s", repositoryWorkloadNamesSQL)
	}

	for _, check := range []struct {
		file      string
		predicate string
		minCount  int
	}{
		{"content_reader_framework_routes.go", "domain_family = 'code'", 1},
		{"content_reader_repository_catalog.go", "facts.domain_family = 'reducer_derived'", 1},
		{"repository_read_model_summary.go", "AND domain_family = 'reducer_derived'", 1},
		{"repository_read_model_summary.go", "domain_family = 'reducer_derived'", 2},
	} {
		raw, err := os.ReadFile(check.file)
		if err != nil {
			t.Fatalf("read %s: %v", check.file, err)
		}
		if got := strings.Count(string(raw), check.predicate); got < check.minCount {
			t.Errorf("%s has %d occurrences of %q, want >= %d", check.file, got, check.predicate, check.minCount)
		}
	}
}
