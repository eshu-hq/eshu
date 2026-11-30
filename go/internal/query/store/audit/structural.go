// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"maps"
	"slices"
	"strings"
)

// systemCatalogPrefixes name the relations that are schema introspection, not a
// store: PostgreSQL system catalogs and information_schema. A read of them
// answers no capability.
var systemCatalogPrefixes = []string{"pg_", "information_schema."}

func isSystemCatalog(name string) bool {
	for _, prefix := range systemCatalogPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// structuralTables are lifecycle and authority joins that scope a read to the
// active generation or to protected classifications. By default they answer no
// capability, so the classifier records them in Used.Structural and emits no
// store token. Whether one answers is a property of the capability, not of the
// statement: the same repository catalog match scopes many capabilities and is
// the answer of one. A capability whose answer is a structural table names it
// in structuralAnswers, which promotes it to read_table:<table> for that
// capability only. Each entry here states why the table is structural.
var structuralTables = map[string]string{
	"ingestion_scopes":  "active-generation lifecycle join",
	"scope_generations": "active-generation lifecycle join",

	"scanner_image_result_fact_classifications":  "protected finding classification join, not an answering store",
	"scanner_image_result_fact_associations":     "protected finding association join, not an answering store",
	"scanner_image_result_evidence_associations": "protected evidence association join, not an answering store",
	"scanner_image_result_advisory_dependencies": "protected advisory dependency join, not an answering store",
}

// structuralAnswer pins one structural table as an answering store of one
// capability (the #10880 arbiter ruling on
// operator.repository_catalog.lookup, design 3).
type structuralAnswer struct {
	capability string
	table      string
	// reason says why the table's rows are the capability's answer.
	reason string
}

// structuralAnswers is the pinned list of structural answers. The guards in
// structural_guards_test.go hold it to the matrix: an entry fails when its
// capability is missing, waived, or unprobed, when its table is not
// structural, or when no probe of the capability reads the table (G2); and a
// probed capability declares read_table:<table> for a structural table if and
// only if it has an entry for it (G3).
var structuralAnswers = []structuralAnswer{
	{
		capability: "operator.repository_catalog.lookup",
		table:      "ingestion_scopes",
		reason:     "the repository catalog match is the answer",
	},
	{
		capability: "freshness.generation_lifecycle",
		table:      "scope_generations",
		reason:     "the generation lifecycle drilldown lists scope_generations rows: they are the answer",
	},
	{
		capability: "freshness.generation_lifecycle",
		table:      "ingestion_scopes",
		reason: "each drilldown row reports its scope's scope_kind, source_system, collector_kind, current active " +
			"generation id and is_active, which listGenerationLifecycleQuery reads from the ingestion_scopes row it joins",
	},
	{
		capability: "freshness.changed_since",
		table:      "ingestion_scopes",
		reason: "the changed-since response reports the resolved scope (scope_id, scope_kind, repository) and its " +
			"current active generation id, which resolveChangedSinceScopeQuery reads from the ingestion_scopes row",
	},
	{
		capability: "freshness.changed_since",
		table:      "scope_generations",
		reason: "the response's since_observed_at, since_is_delta and current_is_delta come from scope_generations " +
			"rows, and resolveChangedSinceGenerationQuery picks the diff's baseline generation from them",
	},
}

// structuralAnswerEvidence marks the evidence of a promoted structural read.
const structuralAnswerEvidence = " [structural answer]"

// addStructural records the first evidence of a structural table read.
func addStructural(used *Used, table, evidence string) {
	if used.Structural == nil {
		used.Structural = map[string]string{}
	}
	if _, seen := used.Structural[table]; !seen {
		used.Structural[table] = evidence
	}
}

// promoteStructural returns a copy of used in which every structural table an
// entry of entries names for capability is a read_table store token. used is
// not modified.
func promoteStructural(entries []structuralAnswer, capability string, used Used) Used {
	out := Used{
		Stores:     maps.Clone(used.Stores),
		Structural: maps.Clone(used.Structural),
		Unresolved: slices.Clone(used.Unresolved),
	}
	if out.Stores == nil {
		out.Stores = map[string]string{}
	}
	for _, entry := range entries {
		if entry.capability != capability {
			continue
		}
		if evidence, ok := used.Structural[entry.table]; ok {
			add(&out, ReadTablePrefix+entry.table, evidence+structuralAnswerEvidence)
		}
	}
	return out
}

// PromoteStructural returns used with each structural table that
// structuralAnswers names for capability promoted to its read_table token, the
// stores the capability's declaration is compared against. It is the one
// promotion choke point: UndeclaredFor and every guard that counts a
// capability's stores go through it.
func PromoteStructural(capability string, used Used) Used {
	return promoteStructural(structuralAnswers, capability, used)
}

// UndeclaredFor compares what capability's probes used to its declaration
// after the structural answers of that capability are promoted. Every
// comparison against a declaration that is not a literal at the call uses it;
// the empty capability promotes nothing, for a classifier case with no
// capability. Undeclared alone suits only a literal declaration.
func UndeclaredFor(capability string, declared []string, used Used) []Violation {
	return Undeclared(declared, PromoteStructural(capability, used))
}
