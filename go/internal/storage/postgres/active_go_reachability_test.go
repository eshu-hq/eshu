// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// TestGoReachabilityScopeIDsGate pins the storage half of the #10095
// canonical-id gate: only canonical repository ids name a go-reachability
// scope, so a URL, a local path, a blank, or a git-scope alias never reaches
// a scope id. scannercomponent.GoReachabilityScopeID owns the canonical
// pattern; this mirror must accept exactly its language.
func TestGoReachabilityScopeIDsGate(t *testing.T) {
	t.Parallel()

	got := goReachabilityScopeIDs([]string{
		"repository:r_10095a01",
		"repository:r_10095a01",
		" https://example.com/owner/repo ",
		"repository:r_0001a055",
		"git-repository:repository:r_10095a01",
		"",
		"repository:r_SHORT",
		"repo://owner/repo",
		"repository:r_10095a01 ",
	})
	want := []string{
		"go-reachability://repository:r_0001a055",
		"go-reachability://repository:r_10095a01",
	}
	if len(got) != len(want) {
		t.Fatalf("goReachabilityScopeIDs() = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("goReachabilityScopeIDs() = %q, want %q", got, want)
		}
	}
	if len(goReachabilityScopeIDs(nil)) != 0 {
		t.Fatalf("goReachabilityScopeIDs(nil) = %q, want empty", goReachabilityScopeIDs(nil))
	}
}

// TestListActiveGoReachabilityFactsQueryProbesScopeGenerationKind pins the
// #10095 probe shape: one (scope_id, generation_id, fact_kind) equality
// probe, the columns of fact_records_scope_generation_idx in order, over the
// active generations only, with no LIMIT (core evidence is never bounded).
func TestListActiveGoReachabilityFactsQueryProbesScopeGenerationKind(t *testing.T) {
	t.Parallel()

	wantFamily, err := facts.DomainFamilyForFactKind(chain.VulnerabilityGoModuleEvidenceFactKind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind: %v", err)
	}
	for _, kind := range goReachabilityEvidenceKinds() {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if family != wantFamily {
			t.Fatalf("go reachability kind %q mapped to %q, want %q", kind, family, wantFamily)
		}
	}
	for _, want := range []string{
		"fact.domain_family = '" + wantFamily + "'",
		"fact.scope_id = ANY($1::text[])",
		"fact.generation_id = ANY($2::text[])",
		"fact.fact_kind = ANY($3::text[])",
		"fact.is_tombstone = FALSE",
		"generation.status = 'active'",
		"JOIN ingestion_scopes AS scope",
		"JOIN scope_generations AS generation",
		"scope.active_generation_id = fact.generation_id",
	} {
		if !strings.Contains(listActiveGoReachabilityFactsQuery, want) {
			t.Fatalf("listActiveGoReachabilityFactsQuery missing %q:\n%s", want, listActiveGoReachabilityFactsQuery)
		}
	}
	if strings.Contains(listActiveGoReachabilityFactsQuery, "LIMIT") {
		t.Fatalf("listActiveGoReachabilityFactsQuery must not bound core evidence:\n%s", listActiveGoReachabilityFactsQuery)
	}
}

// TestGoReachabilityScopeIDsMirrorScannerComponent pins the #10095
// cross-package sync: the storage canonical-id gate must accept exactly the
// language scannercomponent.GoReachabilityScopeID owns, so an owner-pattern
// change fails this build instead of silently unloading Go evidence
// (fail-closed to pre-#10095 verdicts). Every accepted id must map to the
// owner's scope id, and every refused input must refuse on both sides.
func TestGoReachabilityScopeIDsMirrorScannerComponent(t *testing.T) {
	t.Parallel()

	for _, repositoryID := range []string{
		"repository:r_10095a01",
		"repository:r_0001a055",
		"repository:r_ffffffff",
		"repository:r_00000000",
		" https://example.com/owner/repo ",
		"repository:r_SHORT",
		"repository:r_10095A01",
		"repository:r_10095a0",
		"repository:r_10095a011",
		"git-repository:repository:r_10095a01",
		"repo://owner/repo",
		"",
	} {
		ownerScope, ownerErr := scannercomponent.GoReachabilityScopeID(strings.TrimSpace(repositoryID))
		mirrorScopes := goReachabilityScopeIDs([]string{repositoryID})
		if ownerErr != nil {
			if len(mirrorScopes) != 0 {
				t.Fatalf("goReachabilityScopeIDs(%q) = %q, want nothing: owner refuses it", repositoryID, mirrorScopes)
			}
			continue
		}
		if len(mirrorScopes) != 1 || mirrorScopes[0] != ownerScope {
			t.Fatalf("goReachabilityScopeIDs(%q) = %q, want [%q]: mirror disagrees with scannercomponent.GoReachabilityScopeID", repositoryID, mirrorScopes, ownerScope)
		}
		if wantScope := scannercomponent.GoReachabilityScopePrefix + strings.TrimSpace(repositoryID); ownerScope != wantScope {
			t.Fatalf("scannercomponent.GoReachabilityScopeID(%q) = %q, want %q", repositoryID, ownerScope, wantScope)
		}
	}
}

// TestGoReachabilityEvidenceKindsAreTheTwoLoaderKinds pins the kind list the
// probe carries: the two govulncheck evidence kinds plus the
// scanner_worker.warning kind the cross-scope stage loads so the reducer can
// join a failed scan's failure class (#10029 R2), in chain-package spelling.
func TestGoReachabilityEvidenceKindsAreTheTwoLoaderKinds(t *testing.T) {
	t.Parallel()

	want := []string{
		chain.VulnerabilityGoModuleEvidenceFactKind,
		chain.VulnerabilityGoCallReachabilityFactKind,
		facts.ScannerWorkerWarningFactKind,
	}
	got := goReachabilityEvidenceKinds()
	if len(got) != len(want) {
		t.Fatalf("goReachabilityEvidenceKinds() = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("goReachabilityEvidenceKinds() = %q, want %q", got, want)
		}
	}
}

// TestGoReachabilityScopeResolutionNamesOnlyActiveGenerations pins the pairs the
// writer locks and rechecks (#11327): a pair is resolved only when the scope's pointer
// names a generation whose status is active, the same condition the writer's recheck
// applies, so a pointer naming a generation that is not active cannot make every pass
// that names it abort forever.
func TestGoReachabilityScopeResolutionNamesOnlyActiveGenerations(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"JOIN scope_generations AS generation",
		"generation.generation_id = scope.active_generation_id",
		"generation.status = 'active'",
		"scope.scope_id = ANY($1::text[])",
	} {
		if !strings.Contains(goReachabilityScopeResolutionSQL, want) {
			t.Fatalf("goReachabilityScopeResolutionSQL missing %q:\n%s", want, goReachabilityScopeResolutionSQL)
		}
	}
}

// TestGoReachabilityDomainFamilyPredicateForKinds pins fail-closed wrapping of
// ErrUnknownFactDomainFamily and multi-family IN formatting for go-reachability
// domain_family derivation.
func TestGoReachabilityDomainFamilyPredicateForKinds(t *testing.T) {
	t.Parallel()

	if _, err := goReachabilityDomainFamilyPredicateForKinds(nil); err == nil {
		t.Fatal("empty kinds error = nil, want non-nil")
	}
	if _, err := goReachabilityDomainFamilyPredicateForKinds([]string{"unknown.go_reachability_kind"}); !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("unmapped kind error = %v, want wrapping ErrUnknownFactDomainFamily", err)
	}
	gotMulti, err := goReachabilityDomainFamilyPredicateForKinds([]string{
		chain.VulnerabilityGoModuleEvidenceFactKind,
		"file",
	})
	if err != nil {
		t.Fatalf("multi-family error = %v, want nil", err)
	}
	if want := "fact.domain_family IN ('code', 'supply_chain')"; gotMulti != want {
		t.Fatalf("multi-family predicate = %q, want %q", gotMulti, want)
	}
}
