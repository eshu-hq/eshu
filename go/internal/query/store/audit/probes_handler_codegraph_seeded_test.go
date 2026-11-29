// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestAuditCatchesTheTopicNameSelectorDeclaration is the seeded pair for the
// graph token of code_search.topic_investigation. A repository name misses
// the content catalog, so the topic route's repository selector
// (CodeHandler.applyRepositorySelectorForCapability) falls back to a graph
// lookup, the same class as code_search.symbol_lookup. The capability fails
// under its declaration without graph and passes under the matrix with no
// unresolved read (the content_pool CTE needs the exact-name shadow rule).
func TestAuditCatchesTheTopicNameSelectorDeclaration(t *testing.T) {
	const capability = "code_search.topic_investigation"
	declared := declaredStores(t)
	used := usedByHandlerCapability(t, capability)
	for _, p := range handlerProbes() {
		if p.capability != capability {
			continue
		}
		if probeUsed, _ := handlerUsed(p); len(probeUsed.Unresolved) != 0 {
			t.Errorf("GREEN: %s / %s has unresolved reads: %v", capability, p.variant, probeUsed.Unresolved)
		}
	}
	if !slices.ContainsFunc(audit.Undeclared(withoutStore(declared[capability], audit.StoreGraph), used),
		func(v audit.Violation) bool { return v.Store == audit.StoreGraph }) {
		t.Errorf("RED: %s under the declaration without graph did not fail on graph", capability)
	}
	if got := audit.Undeclared(declared[capability], used); len(got) != 0 {
		t.Errorf("GREEN: %s still fails under the matrix declaration %v: %v", capability, declared[capability], got)
	}
}

// symbolGraphCapabilities are the capabilities served only through routes the
// source credits to other capabilities: execute_language_query sends POST
// /api/v0/code/language-query (credited to symbol_graph.language_entities), and
// class_methods' analyze_code_relationships sends the relationship, story,
// call-chain and dead-code routes. Their reads are audited by the tool replay.
var symbolGraphCapabilities = []string{
	"symbol_graph.argument_names",
	"symbol_graph.class_methods",
	"symbol_graph.decorators",
}

// TestToolReplayAuditsTheSymbolGraphDeclarations is the seeded pair for the
// [graph, content_search] declarations of the three symbol_graph
// capabilities. Each capability's replay must serve a language-query request
// that reads a store, must fail with graph dropped and with content_search
// dropped from its declaration on a replay of its own probes, and must pass
// under the matrix.
func TestToolReplayAuditsTheSymbolGraphDeclarations(t *testing.T) {
	const languageQuery = "POST /api/v0/code/language-query"
	declared := declaredStores(t)
	covered := map[string]bool{}
	for _, capability := range symbolGraphCapabilities {
		covered[capability] = true
	}
	replays := toolReplays(t, covered)
	for _, capability := range symbolGraphCapabilities {
		if !slices.ContainsFunc(replays, func(r toolReplay) bool {
			return r.capability == capability && r.served && r.pattern == languageQuery && r.reads > 0
		}) {
			t.Errorf("%s: no served replay of %s read a store", capability, languageQuery)
		}
	}
	if got := toolReplayProblems(declared, replays, toolReplayExemptions); len(got) != 0 {
		t.Fatalf("GREEN: the symbol graph replay fails under the matrix: %v", got)
	}
	for _, capability := range symbolGraphCapabilities {
		for _, store := range []string{audit.StoreGraph, audit.StoreContentSearch} {
			planted := maps.Clone(declared)
			planted[capability] = withoutStore(declared[capability], store)
			problems := toolReplayProblems(planted, replays, toolReplayExemptions)
			// The failure must come from a replay of this capability's own probe,
			// so the read is proven by the probes filed here, not only by another
			// capability's probes on the same route.
			own := "request POST probe " + capability + " / "
			if !slices.ContainsFunc(problems, func(p string) bool {
				return strings.HasPrefix(p, capability+": tool ") && strings.Contains(p, own) && strings.Contains(p, " reads "+store+" ")
			}) {
				t.Errorf("RED: %s without %s did not fail a replay of its own probes; got %d problems", capability, store, len(problems))
			}
		}
	}
}
