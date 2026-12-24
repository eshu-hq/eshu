// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"strings"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
)

// Constants aliasing sdkgraph for core callers.
const (
	InfraSearchKeyIndexName     = sdkgraph.InfraSearchKeyIndexName
	InfraSearchKeyMaxChars      = sdkgraph.InfraSearchKeyMaxChars
	InfraSearchKeyProperty      = sdkgraph.InfraSearchKeyProperty
	InfraSearchOverflowNo       = sdkgraph.InfraSearchOverflowNo
	InfraSearchOverflowProperty = sdkgraph.InfraSearchOverflowProperty
	InfraSearchOverflowYes      = sdkgraph.InfraSearchOverflowYes
)

// Variables and functions aliasing sdkgraph for core callers.
var (
	InfraSearchKeyLabels  = sdkgraph.InfraSearchKeyLabels
	IsInfraSearchKeyLabel = sdkgraph.IsInfraSearchKeyLabel
)

// neo4jInfraSearchKeyIndex returns the one Neo4j-only FULLTEXT index over
// infra_search_key and infra_search_ovf on every infra search label. The
// keyword analyzer keeps the whole key one term so a leading-wildcard query
// matches a substring; eventually_consistent false makes a committed write
// visible to the next read. NornicDB gets no such index: it cannot evaluate
// the writer clause that fills the key (it stores the expression text,
// measured on the pinned image), so its writers omit the clause.
func neo4jInfraSearchKeyIndex() string {
	return "CREATE FULLTEXT INDEX " + InfraSearchKeyIndexName + " IF NOT EXISTS " +
		"FOR (n:" + strings.Join(InfraSearchKeyLabels(), "|") + ") " +
		"ON EACH [n." + InfraSearchKeyProperty + ", n." + InfraSearchOverflowProperty + "] " +
		"OPTIONS {indexConfig: {`fulltext.analyzer`: 'keyword', `fulltext.eventually_consistent`: false}}"
}
