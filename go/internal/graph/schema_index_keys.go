// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// MaxIndexKeyBytes is the largest total UTF-8 byte length Eshu writes into the
// string slots of one graph index key.
//
// Neo4j RANGE indexes (range-1.0) reject a key above a fixed size with
// "Property value is too large to index" (#7058). Measured on
// neo4j:2026-community (2026.08.1): a single string key is accepted up to 8164
// bytes and a (string, string, int) node-key constraint such as Function
// (name, path, line_number) up to 8151 string bytes in total. 8000 sits below
// both and leaves room for a third short string slot (K8sResource and
// CrossplaneClaim also key on kind).
const MaxIndexKeyBytes = 8000

// IndexKey is one label- or relationship-type-scoped property index or
// uniqueness constraint from the Go-owned graph schema.
type IndexKey struct {
	// Name is the DDL name, for example "function_unique".
	Name string
	// Label is the node label (or relationship type when IsRelationship is
	// true) the index or constraint applies to.
	Label string
	// Properties are the indexed properties in DDL order.
	Properties []string
	// IsRelationship reports whether the index targets a relationship type
	// rather than a node label.
	IsRelationship bool
}

var (
	schemaIndexKeyPattern = regexp.MustCompile(
		`^CREATE (?:CONSTRAINT|INDEX) (\w+) IF NOT EXISTS FOR \(\s*\w+\s*:\s*(\w+)\s*\) (?:REQUIRE|ON) (.+?)(?: IS UNIQUE| IS NODE KEY)?$`,
	)
	schemaRelIndexKeyPattern = regexp.MustCompile(
		`^CREATE INDEX (\w+) IF NOT EXISTS FOR \(\)-\[\s*\w+\s*:\s*(\w+)\s*\]-\(\) ON (.+?)$`,
	)
	schemaIndexPropertyPattern = regexp.MustCompile(`^\w+\.(\w+)$`)

	schemaIndexKeysOnce      sync.Once
	schemaIndexKeysByLabel   map[string][][]string
	schemaRelIndexKeysByType map[string][][]string
)

// SchemaIndexKeys returns every node property index and uniqueness
// constraint the schema can create on any supported backend, deduplicated by
// DDL name. It returns an error naming each index statement whose shape it
// cannot read, so a new index shape cannot be silently left unguarded.
// Fulltext indexes are excluded: they tokenize values instead of storing one
// bounded key per node. That includes the #7245 infra_search_key_ft index,
// whose term bound the writer clause enforces instead (InfraSearchKeyMaxChars).
func SchemaIndexKeys() ([]IndexKey, error) {
	statements := make([]string, 0, len(schemaConstraints)+len(schemaPerformanceIndexes)+2*len(uidConstraintLabels))
	statements = append(statements, schemaConstraints...)
	stmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		return nil, err
	}
	statements = append(statements, stmts...)

	seen := make(map[string]bool, len(statements))
	keys := make([]IndexKey, 0, len(statements))
	var errs []error
	for _, stmt := range statements {
		// DROP statements retire an older constraint (#7095); they create no
		// key to bound.
		if isFulltextSchemaStatement(stmt) || strings.HasPrefix(stmt, "DROP ") {
			continue
		}
		key, err := parseSchemaIndexKey(stmt)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[key.Name] {
			continue
		}
		seen[key.Name] = true
		keys = append(keys, key)
	}
	return keys, errors.Join(errs...)
}

func initSchemaIndexKeyMaps() {
	schemaIndexKeysOnce.Do(func() {
		keys, _ := SchemaIndexKeys()
		schemaIndexKeysByLabel = make(map[string][][]string)
		schemaRelIndexKeysByType = make(map[string][][]string)
		for _, k := range keys {
			if k.IsRelationship {
				schemaRelIndexKeysByType[k.Label] = append(schemaRelIndexKeysByType[k.Label], k.Properties)
				continue
			}
			schemaIndexKeysByLabel[k.Label] = append(schemaIndexKeysByLabel[k.Label], k.Properties)
		}
	})
}

// SchemaIndexKeysByLabel returns the node schema index keys grouped by label as
// property lists, computed once. Relationship property indexes are returned by
// SchemaRelationshipIndexKeysByType; SchemaIndexKeys returns both. Unreadable
// statements are omitted here; the SchemaIndexKeys error is what tests assert
// on.
func SchemaIndexKeysByLabel() map[string][][]string {
	initSchemaIndexKeyMaps()
	return schemaIndexKeysByLabel
}

// SchemaRelationshipIndexKeysByType returns the relationship property index
// keys grouped by relationship type as property lists, computed once.
func SchemaRelationshipIndexKeysByType() map[string][][]string {
	initSchemaIndexKeyMaps()
	return schemaRelIndexKeysByType
}

func isFulltextSchemaStatement(stmt string) bool {
	return strings.HasPrefix(stmt, "CALL ") || strings.Contains(stmt, "FULLTEXT")
}

// parseSchemaIndexKey reads one CREATE INDEX or CREATE CONSTRAINT statement on
// a node label or relationship type.
func parseSchemaIndexKey(stmt string) (IndexKey, error) {
	isRel := false
	m := schemaIndexKeyPattern.FindStringSubmatch(stmt)
	if m == nil {
		m = schemaRelIndexKeyPattern.FindStringSubmatch(stmt)
		if m == nil {
			return IndexKey{}, fmt.Errorf("unrecognized schema index statement %q", stmt)
		}
		isRel = true
	}
	body := strings.TrimSpace(m[3])
	body = strings.TrimSuffix(strings.TrimPrefix(body, "("), ")")
	parts := strings.Split(body, ",")
	props := make([]string, 0, len(parts))
	for _, part := range parts {
		pm := schemaIndexPropertyPattern.FindStringSubmatch(strings.TrimSpace(part))
		if pm == nil {
			return IndexKey{}, fmt.Errorf("unrecognized property %q in schema index statement %q", part, stmt)
		}
		props = append(props, pm[1])
	}
	return IndexKey{Name: m[1], Label: m[2], Properties: props, IsRelationship: isRel}, nil
}
