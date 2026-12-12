// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestWorkingContextHubScaleStaysUnderByteBudget is the hub-scale budget proof:
// an iac-eks-argocd-shaped repository with 250 reverse dependents and dozens of
// edges in every section must serialize under 10,240 bytes in both response
// forms, keep exact section totals, and answer byte-identically on repeat.
func TestWorkingContextHubScaleStaysUnderByteBudget(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{fixture: hubFixture(48)}

	first := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID), true, nil)
	if first.status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", first.status, first.body)
	}
	plain := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID), false, nil)
	if plain.status != http.StatusOK {
		t.Fatalf("plain status = %d, want 200", plain.status)
	}
	t.Logf("hub-scale response bytes: envelope=%d plain=%d", len(first.body), len(plain.body))
	for form, body := range map[string][]byte{"envelope": first.body, "plain": plain.body} {
		if len(body) >= MaxResponseBytes {
			t.Fatalf("%s body = %d bytes, want < %d", form, len(body), MaxResponseBytes)
		}
	}

	second := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID), true, nil)
	if !bytes.Equal(first.body, second.body) {
		t.Fatalf("repeated calls differ:\nfirst=%s\nsecond=%s", first.body, second.body)
	}

	got := decodeEnvelope(t, first.body)
	if got.ReverseDependentsCount != 250 {
		t.Fatalf("reverse_dependents_count = %d, want 250", got.ReverseDependentsCount)
	}
	wantTotals := map[string]struct {
		section Section
		total   int
	}{
		"gitops_controllers":  {got.GitOpsControllers, 320},
		"platform_providers":  {got.PlatformProviders, 85},
		"ci_cd_dependencies":  {got.CICDDependencies, 52},
		"package_and_tf_deps": {got.PackageAndTFDeps, 55},
	}
	for name, want := range wantTotals {
		if want.section.Total != want.total || !want.section.TotalExact {
			t.Errorf("%s total = %d exact=%v, want %d exact", name, want.section.Total, want.section.TotalExact, want.total)
		}
		if !want.section.Truncated || len(want.section.Items) == 0 || len(want.section.Items) > want.section.Cap {
			t.Errorf("%s items = %d cap=%d truncated=%v, want 1..cap and truncated", name, len(want.section.Items), want.section.Cap, want.section.Truncated)
		}
	}
	for _, item := range got.GitOpsControllers.Items {
		if item.Direction != DirectionIncoming {
			t.Errorf("gitops_controllers item %q direction = %q, want incoming controllers ranked before outgoing targets", item.Name, item.Direction)
		}
	}
	for _, item := range got.PackageAndTFDeps.Items {
		if item.Direction != DirectionOutgoing {
			t.Errorf("package_and_tf_deps item %q direction = %q, want outgoing", item.Name, item.Direction)
		}
	}
	if got.Environments.Total != 15 {
		t.Errorf("environments total = %d, want 15", got.Environments.Total)
	}
	if got.RiskTier != RiskCritical {
		t.Errorf("risk_tier = %q, want %q", got.RiskTier, RiskCritical)
	}
	if got.Budget.RelationshipScanTruncated {
		t.Errorf("relationship_scan_truncated = true, want false under the scan limit")
	}
}

// TestWorkingContextAdversarialStringsStayUnderByteBudget proves the budget
// holds for its own reasons: 1 KiB names, long ids, and control characters
// that JSON escapes six-fold must still serialize under the limit.
func TestWorkingContextAdversarialStringsStayUnderByteBudget(t *testing.T) {
	t.Parallel()
	fixture := hubFixture(1024)
	hostile := strings.Repeat("\x01", 200) + strings.Repeat("é", 300)
	for i := range fixture.incoming {
		fixture.incoming[i].otherName = hostile + fixture.incoming[i].otherName
		fixture.incoming[i].evidenceType = strings.Repeat("evidence_", 40)
	}
	for i := range fixture.instanceEnvs {
		fixture.instanceEnvs[i].environment = fmt.Sprintf("%s-%02d", strings.Repeat("env", 200), i)
	}
	fixture.repoName = strings.Repeat("\x02", 1024)
	graph := &fakeGraph{fixture: fixture}

	for _, envelope := range []bool{true, false} {
		resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID), envelope, nil)
		if resp.status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", resp.status, resp.body)
		}
		t.Logf("adversarial response bytes (envelope=%v): %d", envelope, len(resp.body))
		if len(resp.body) >= MaxResponseBytes {
			t.Fatalf("body = %d bytes (envelope=%v), want < %d", len(resp.body), envelope, MaxResponseBytes)
		}
		if envelope {
			got := decodeEnvelope(t, resp.body)
			assertStringBounds(t, got)
			if !got.Budget.StringsTruncated {
				t.Errorf("strings_truncated = false, want true for 1 KiB names")
			}
			if got.ReverseDependentsCount != 250 || got.GitOpsControllers.Total != 320 {
				t.Errorf("counts changed under trimming: reverse=%d gitops=%d", got.ReverseDependentsCount, got.GitOpsControllers.Total)
			}
		}
	}
}

// TestWorkingContextRelationshipScanOverflowIsFlagged proves a repository
// whose distinct related-repository count exceeds the scan limit reports the
// section totals as lower bounds instead of presenting them as exact, while
// reverse_dependents_count stays exact through its own aggregate.
func TestWorkingContextRelationshipScanOverflowIsFlagged(t *testing.T) {
	t.Parallel()
	fixture := hubFixture(20)
	fixture.incoming = nil
	for i := range RelationshipScanLimit + 50 {
		fixture.incoming = append(fixture.incoming, fakeEdge{otherID: fmt.Sprintf("repository:r_many_%05d", i), otherName: fmt.Sprintf("many-%05d", i), relType: "DEPENDS_ON", evidenceType: "terraform_app_repo", sourceTool: "terraform"})
	}
	graph := &fakeGraph{fixture: fixture}
	resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID), true, nil)
	if resp.status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.status, resp.body)
	}
	if len(resp.body) >= MaxResponseBytes {
		t.Fatalf("body = %d bytes, want < %d", len(resp.body), MaxResponseBytes)
	}
	got := decodeEnvelope(t, resp.body)
	if !got.Budget.RelationshipScanTruncated {
		t.Fatalf("relationship_scan_truncated = false, want true")
	}
	if got.PackageAndTFDeps.TotalExact {
		t.Errorf("package_and_tf_deps total_exact = true, want false after scan overflow")
	}
	if got.ReverseDependentsCount != RelationshipScanLimit+50 {
		t.Errorf("reverse_dependents_count = %d, want exact %d", got.ReverseDependentsCount, RelationshipScanLimit+50)
	}
}

// TestWorkingContextQueriesAreBoundedAndAnchored asserts every graph read the
// route issues is anchored on the repository id and either aggregates to a
// fixed row or carries a parameterized LIMIT, so the budget never depends on
// Go-side trimming of an unbounded read.
func TestWorkingContextQueriesAreBoundedAndAnchored(t *testing.T) {
	t.Parallel()
	graph := &fakeGraph{fixture: hubFixture(20)}
	resp := serve(t, graph, querycontract.ProfileLocalAuthoritative, workingContextPath(argocdID), true, nil)
	if resp.status != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.status)
	}
	calls := graph.recorded()
	if len(calls) != 9 {
		t.Fatalf("graph calls = %d, want 9 (lookup + 8 section reads)", len(calls))
	}
	for _, call := range calls {
		cypher := querycontract.NormalizeCypherWhitespace(call.cypher)
		if !strings.Contains(cypher, "(r:Repository {id: $repo_id})") {
			t.Errorf("query not anchored on Repository id: %s", cypher)
		}
		if !strings.Contains(cypher, "LIMIT $scan_limit") && !strings.Contains(cypher, "LIMIT 1") && !strings.Contains(cypher, "count(DISTINCT dependent.id)") {
			t.Errorf("query has no bound: %s", cypher)
		}
	}
}

// assertStringBounds checks every graph-sourced string honors its byte bound.
func assertStringBounds(t *testing.T, got Response) {
	t.Helper()
	check := func(field, value string, limit int) {
		if len(value) > limit {
			t.Errorf("%s = %d bytes, want <= %d", field, len(value), limit)
		}
	}
	check("repo.id", got.Repo.ID, maxStringBytes)
	check("repo.name", got.Repo.Name, maxStringBytes)
	for _, section := range []Section{got.GitOpsControllers, got.PlatformProviders, got.CICDDependencies, got.PackageAndTFDeps} {
		for _, item := range section.Items {
			check("item.id", item.ID, maxStringBytes)
			check("item.name", item.Name, maxStringBytes)
			for _, evidence := range item.EvidenceTypes {
				check("item.evidence_types", evidence, maxLabelBytes)
			}
		}
	}
	for _, env := range got.Environments.Items {
		check("environments.name", env.Name, maxLabelBytes)
	}
	for _, handle := range got.ReverseDependentsSample {
		check("reverse_dependents_sample.name", handle.Name, maxStringBytes)
	}
}
