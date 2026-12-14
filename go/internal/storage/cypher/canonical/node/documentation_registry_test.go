// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestDocumentationRegistryMatchesRetractDisjunction binds the
// documentation_edges registry to the relationship-type disjunction of every
// documentation retract (#12263). A type written but not retracted survives
// every reprojection; a type retracted but missing from the registry is one
// the Ifá baseline gate stops asserting.
func TestDocumentationRegistryMatchesRetractDisjunction(t *testing.T) {
	t.Parallel()
	relTypes := regexp.MustCompile(`\[rel:([A-Z_|]+)\]`)
	registry := DocumentationMaterializedEdgeTypes()
	want := make([]string, 0, len(registry))
	for relType := range registry {
		want = append(want, relType)
	}
	sort.Strings(want)
	for name, cypher := range map[string]string{
		"scope":    RetractDocumentationEdgesCypher,
		"document": RetractDocumentationEdgesByDocumentCypher,
		"section":  RetractDocumentationEdgesBySectionCypher,
	} {
		match := relTypes.FindStringSubmatch(cypher)
		if match == nil {
			t.Fatalf("%s retract has no relationship disjunction: %q", name, cypher)
		}
		got := strings.Split(match[1], "|")
		sort.Strings(got)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s retract deletes %v, registry declares %v", name, got, want)
		}
	}
}

// TestDocumentationWriteTemplatesOnlyWriteRegisteredTypes proves every write
// template MERGEs a registered relationship type.
func TestDocumentationWriteTemplatesOnlyWriteRegisteredTypes(t *testing.T) {
	t.Parallel()
	registry := DocumentationMaterializedEdgeTypes()
	merge := regexp.MustCompile(`MERGE \(section\)-\[rel:([A-Z_]+)\]->`)
	for name, cypher := range map[string]string{
		"entity":         BatchCanonicalDocumentationEntityEdgeCypher,
		"workload":       BatchCanonicalDocumentationWorkloadEdgeCypher,
		"cloud_resource": BatchCanonicalDocumentationCloudResourceEdgeCypher,
		"repository":     BatchCanonicalDocumentationRepositoryEdgeCypher,
		"repository_url": BatchCanonicalDocumentationRepositoryURLEdgeCypher,
	} {
		match := merge.FindStringSubmatch(cypher)
		if match == nil {
			t.Fatalf("%s template has no section relationship MERGE", name)
		}
		if _, ok := registry[match[1]]; !ok {
			t.Errorf("%s template writes unregistered type %s", name, match[1])
		}
	}
}
