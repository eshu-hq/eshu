// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import "strings"

// repositoryDependencyRelationshipTypes is the single source of truth for the
// eight repository dependency relationship types (#10826). The Postgres
// read-model count and every graph fallback must agree on this set, or a
// repository whose only edges are CORRELATES_DEPLOYABLE_UNIT counts zero in
// one path and non-zero in the other. It lives here (not in a handler family)
// for the same reason as RepoProjection in projection.go: the repository
// routes, the staying root read models, and the infra summary stayers share
// one row shape without importing each other.
var repositoryDependencyRelationshipTypes = []string{
	"DEPENDS_ON",
	"USES_MODULE",
	"DEPLOYS_FROM",
	"DISCOVERS_CONFIG_IN",
	"PROVISIONS_DEPENDENCY_FOR",
	"READS_CONFIG_FROM",
	"RUNS_ON",
	"CORRELATES_DEPLOYABLE_UNIT",
}

// RepositoryDependencyRelationshipTypes returns the eight repository
// dependency relationship types. It returns a copy so callers cannot mutate
// the shared set.
func RepositoryDependencyRelationshipTypes() []string {
	types := make([]string, len(repositoryDependencyRelationshipTypes))
	copy(types, repositoryDependencyRelationshipTypes)
	return types
}

// RepositoryDependencyRelationshipCypherAlternation returns the eight types
// joined as a Cypher relationship-type alternation (A|B|...), byte-identical
// to the alternation the graph fallback queries already splice inline.
func RepositoryDependencyRelationshipCypherAlternation() string {
	return strings.Join(repositoryDependencyRelationshipTypes, "|")
}

// RepositoryDependencyRelationshipSQLList returns the eight types as the inner
// lines of a SQL IN list, byte-identical to the IN lists the
// resolved_relationships readers already carry inline: two-tab-indented,
// single-quoted, comma-separated, no trailing comma.
func RepositoryDependencyRelationshipSQLList() string {
	quoted := make([]string, len(repositoryDependencyRelationshipTypes))
	for i, relType := range repositoryDependencyRelationshipTypes {
		quoted[i] = "'" + relType + "'"
	}
	return "\t\t" + strings.Join(quoted, ",\n\t\t")
}
