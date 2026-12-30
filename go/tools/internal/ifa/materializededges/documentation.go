// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

// documentationExpectedEdgesRelPath is the repo-root-relative path to the
// hand-derived expected documentation-edge set (#5994).
//
// It lives under this package's testdata/ tree rather than
// testdata/cassettes/: it is a gate ASSERTION file, and the offline cassette
// validator globs every testdata/cassettes/*/*.json as a replay cassette.
// Same split the SQL and code-call families use, and for the same reason.
//
// This is the SAME file the live gate scripts pass to `eshu-ifa assert-edges`
// (scripts/lib/ifa_documentation_live.sh), in the shared ExpectedEdge
// {relationship_type, source_entity_id, target_entity_id} shape LoadExpectedEdges
// reads -- not a family-specific schema. A prior version of this file used its
// own 3-field {section_uid, target_entity_id, target_kind} schema pointed at a
// SEPARATE offline-only fixture; that let the pure guard and the live gate
// silently assert two different graphs (the offline fixture's targets were
// invented shapes, "func:payments.Charge" and "sqltable:public.payments",
// that never matched a real graph uid -- exactly the false-green class commit
// 42e188ba1 was withdrawn for). documentationFamilyOdu() now projects the
// committed cassette (documentation_family_catalog.go), so the resolver and
// the live gate read the same fact set and the same expected-edge fixture and
// cannot drift.
const documentationExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/documentation/ifa-documentation-family-live-expected-edges.json"

// documentationFamilyExpectedEdgesPath joins repoRoot onto the fixture path.
func documentationFamilyExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, documentationExpectedEdgesRelPath)
}

// documentationFamilyOduName duplicates the documentation family's Odù name
// from ifa's documentation_family_catalog.go, which still needs its own copy to
// seed the compiled catalog. The copy is safe because it feeds a catalog
// LOOKUP: a stale value resolves to a zero Odù and the guard fails loudly.
// The family's scope ID is NOT copied -- see ifa.DocumentationFamilyScopeID.
const (
	documentationFamilyOduName = "odu:ifa-documentation-family"
)

// resolveDocumentationEdgeMaterializedEdges is the documentation_edges family's
// vacuity guard (#5994). Mirrors resolveCodeCallMaterializedEdges's shape.
//
// It runs the production extractor over the Odù's facts and asserts the result
// equals the hand-derived set exactly, using the SAME shared ExpectedEdge
// fixture format and loader the live `eshu-ifa assert-edges -domain
// documentation_edges` call reads. A decode failure is fatal rather than
// ignored: quarantined facts mean the fixture no longer validates against the
// contract, and silently projecting the survivors would let the fixture rot
// into a smaller proof than it claims to be.
//
// target_kind is deliberately NOT asserted here, and that is a narrowing from
// the family-specific fixture this guard replaced. ExpectedEdge carries only
// the identity triple (type, source, target), so the writer's target_kind-driven
// template routing -- "workload" to the Workload template keyed on id,
// everything else to the entity template keyed on uid
// (edge/writer/documentation_labels.go) -- is proven by the live assert-edges
// call, not by this guard. A mention whose target_kind flipped while its
// target_entity_id stayed put would read identical here and route to a template
// that finds nothing live; assert-edges reports that as a MISSING edge, and the
// gate triggers cover both the writer and the reducer's extraction. Restoring
// target_kind to this guard would mean re-splitting the fixture format, which is
// what bound the coverage rows to an artifact the live gate never drove.
func resolveDocumentationEdgeMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, err := LoadExpectedEdges(expectedEdgesPath, "documentation_edges")
	if err != nil {
		return false, err.Error()
	}
	if len(expected) == 0 {
		return false, fmt.Sprintf("odù %q: documentation expected edges %s declares no edges; an empty expected set would make the gate vacuous", odu.Name, expectedEdgesPath)
	}
	registry, err := MaterializedEdgeDomainEdgeTypes("documentation_edges")
	if err != nil {
		return false, err.Error()
	}
	if missing := missingDocumentationExpectedTypes(expected, registry); len(missing) > 0 {
		return false, fmt.Sprintf("odù %q: expected-edge set does not cover all registry types, missing: %v", odu.Name, missing)
	}

	rows, quarantined, extractErr := dependency.ExtractDocumentationEdgeRowsWithQuarantine(odu.Facts, ifa.DocumentationFamilyScopeID)
	if extractErr != nil {
		return false, fmt.Sprintf("odù %q: ExtractDocumentationEdgeRowsWithQuarantine failed: %v", odu.Name, extractErr)
	}
	if len(quarantined) > 0 {
		return false, fmt.Sprintf("odù %q: %d fact(s) quarantined by the decoder; the fixture no longer validates against the documentation contract, so any edge set derived from the survivors understates what it claims to prove",
			odu.Name, len(quarantined))
	}

	linkRows, linkQuarantined, linkErr := docgraph.LinkEdgeRows(odu.Facts, ifa.DocumentationFamilyScopeID)
	if linkErr != nil {
		return false, fmt.Sprintf("odù %q: LinkEdgeRows failed: %v", odu.Name, linkErr)
	}
	if len(linkQuarantined) > 0 {
		return false, fmt.Sprintf("odù %q: %d documentation_link fact(s) quarantined by the decoder; the fixture no longer validates against the documentation contract",
			odu.Name, len(linkQuarantined))
	}

	mentionCount, linkCount := 0, 0
	for _, env := range odu.Facts {
		switch env.FactKind {
		case docs.EntityMentionFactKind:
			mentionCount++
		case docs.LinkFactKind:
			linkCount++
		}
	}

	actual := documentationActualEdges(rows, linkRows, documentationRepositoriesByRemoteURL(odu.Facts))
	if mismatch := compareDocumentationExpectedEdges(odu.Name, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf("odù %q: ExtractDocumentationEdgeRowsWithQuarantine plus LinkEdgeRows reproduces the expected %d-edge set exactly from %d mention(s) and %d link(s), the rest correctly deriving no edge",
		odu.Name, len(expected), mentionCount, linkCount)
}

// documentationActualEdges maps the production rows onto the graph edges the
// writer (edge/writer/documentation_labels.go) would MERGE. A repository
// mention is a DOCUMENTS_REPO edge to the Repository id it names, with the
// repository_id basis. A repository link row carries a normalized URL, so it
// resolves to the one Repository whose normalized remote URL matches, or to
// nothing when none or several do, as the template's size(candidates) = 1
// guard does. When a mention and a link land on the same edge, the
// repository_id basis wins, as the URL template's CASE keeps it. Every other
// mention row is a DOCUMENTS edge.
func documentationActualEdges(mentionRows, linkRows []map[string]any, repositoriesByURL map[string][]string) []ExpectedEdge {
	repoBasis := map[string]string{}
	var repoOrder []string
	addRepo := func(section, repoID, basis string) {
		key := section + "\x00" + repoID
		current, seen := repoBasis[key]
		if !seen {
			repoOrder = append(repoOrder, key)
		}
		if !seen || current != "repository_id" {
			repoBasis[key] = basis
		}
	}

	actual := make([]ExpectedEdge, 0, len(mentionRows)+len(linkRows))
	for _, row := range mentionRows {
		section := anyToStringValue(row["section_uid"])
		target := anyToStringValue(row["target_entity_id"])
		if anyToStringValue(row["target_kind"]) == "repository" {
			addRepo(section, target, "repository_id")
			continue
		}
		actual = append(actual, ExpectedEdge{RelationshipType: "DOCUMENTS", SourceEntityID: section, TargetEntityID: target})
	}
	for _, row := range linkRows {
		if anyToStringValue(row["target_kind"]) != docgraph.TargetKindRepositoryRemoteURL {
			continue
		}
		candidates := repositoriesByURL[anyToStringValue(row["target_entity_id"])]
		if len(candidates) != 1 {
			continue
		}
		addRepo(anyToStringValue(row["section_uid"]), candidates[0], "remote_url")
	}
	for _, key := range repoOrder {
		section, repoID, _ := strings.Cut(key, "\x00")
		actual = append(actual, ExpectedEdge{
			RelationshipType: "DOCUMENTS_REPO",
			SourceEntityID:   section,
			TargetEntityID:   repoID,
			Properties:       map[string]string{"match_basis": repoBasis[key]},
		})
	}
	return actual
}

// documentationRepositoriesByRemoteURL indexes the Odù's repository facts by
// the normalized remote URL the projector writes to
// Repository.normalized_remote_url, through the same production normalizer.
func documentationRepositoriesByRemoteURL(envelopes []facts.Envelope) map[string][]string {
	out := map[string][]string{}
	for _, env := range envelopes {
		if env.FactKind != "repository" || env.IsTombstone {
			continue
		}
		repoID := anyToStringValue(env.Payload["repo_id"])
		normalized := repositoryidentity.NormalizeRemoteURL(anyToStringValue(env.Payload["remote_url"]))
		if repoID == "" || normalized == "" {
			continue
		}
		out[normalized] = append(out[normalized], repoID)
	}
	return out
}

// missingDocumentationExpectedTypes reports any registry-owned documentation
// relationship type (DOCUMENTS and, since #12263, DOCUMENTS_REPO) the
// expected-edge fixture never exercises. It is registry-derived rather than
// hand-checked so a new documentation writer relationship type cannot go
// silently unasserted the way #5994's review found this guard had no such
// check at all.
func missingDocumentationExpectedTypes(expected []ExpectedEdge, registry map[string]struct{}) []string {
	present := make(map[string]struct{}, len(expected))
	for _, edge := range expected {
		present[edge.RelationshipType] = struct{}{}
	}
	var missing []string
	for edgeType := range registry {
		if _, ok := present[edgeType]; !ok {
			missing = append(missing, edgeType)
		}
	}
	sort.Strings(missing)
	return missing
}

// compareDocumentationExpectedEdges reports the exact-set mismatch between the
// hand-derived expectation and what the extractor actually produced, naming
// both directions.
//
// Both directions matter and for different reasons: a MISSING edge means the
// extractor stopped projecting something the graph is supposed to carry, and an
// EXTRA edge means it started projecting something nobody derived — which is
// how a gate that only checked "did we get at least the expected ones" would
// certify a quietly larger graph.
func compareDocumentationExpectedEdges(oduName string, expected, actual []ExpectedEdge) string {
	want := make(map[string]int, len(expected))
	got := make(map[string]int, len(actual))
	for _, edge := range expected {
		want[edge.Key()]++
	}
	for _, edge := range actual {
		got[edge.Key()]++
	}
	var missing, extra []string
	for key, count := range want {
		if got[key] < count {
			missing = append(missing, key)
		}
	}
	for key, count := range got {
		if count > want[key] {
			extra = append(extra, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) == 0 && len(extra) == 0 {
		return ""
	}
	return fmt.Sprintf("odù %q: documentation edge set does not match %d hand-derived edge(s); MISSING: %s; EXTRA: %s",
		oduName, len(expected), strings.Join(missing, ", "), strings.Join(extra, ", "))
}
