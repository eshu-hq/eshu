// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// sqlFragment is the shape half of the census fragment gate: a FROM or JOIN
// that names a relation and continues like SQL — a bare or AS alias, a
// format verb spliced after the name, a comma taking the next FROM item, a
// clause keyword, a subquery parenthesis, or the end of a concatenated
// fragment. Shape alone cannot tell SQL from prose such as "collected from
// systems such as Confluence", so a gate-passing literal is classified only
// when it names a store-bearing relation as a FROM or JOIN item
// (knownRelationNamed); a gate-failing literal that does name one fails
// closed in Unresolved, so no such read is skipped unseen.
var sqlFragment = regexp.MustCompile(
	`(?i)\b(?:from|join)\s+[a-z_][a-z0-9_.]*(?:\s*%(?:\[\d+\])?[svq])?(?:\s+[a-z_][a-z0-9_]*)?\s*(?:\(|,|\s(?:as\s+[a-z_]|on\b|where\b|join\b|left\b|inner\b|cross\b|group\b|order\b|limit\b|for\b)|;|$)`,
)

// sqlFragmentHint is the cheap pre-check for the fail-closed net: only a
// literal with a FROM or JOIN word can name a relation in that position.
var sqlFragmentHint = regexp.MustCompile(`(?i)\b(?:from|join)\s`)

// kindLiteral recognizes a string literal shaped like a fact kind; it counts
// only when the generated registry knows it or it is reducer-owned, so an
// ordinary identifier never reads as a kind.
var kindLiteral = regexp.MustCompile(`^[a-z][a-z0-9_.]*$`)

func isFactKindLiteral(text string) bool {
	if !kindLiteral.MatchString(text) {
		return false
	}
	if strings.HasPrefix(text, reducerKindPrefix) {
		return true
	}
	_, ok := facts.FactKindRegistryEntryFor(text)
	return ok
}

var createRelation = regexp.MustCompile(
	`(?i)create\s+(?:or\s+replace\s+)?(?:unlogged\s+)?(?:materialized\s+)?(?:table|view)\s+(?:if\s+not\s+exists\s+)?([a-z_][a-z0-9_.]*)`,
)

var (
	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	lineComment  = regexp.MustCompile(`(?m)(?://|--).*$`)
)

// createClauseWords are words that open a CREATE clause and so can never be
// the relation a CREATE TABLE or VIEW statement names; a match that captures
// one read prose or a templated name (CREATE TABLE IF NOT EXISTS %s), not DDL.
var createClauseWords = map[string]struct{}{"if": {}, "as": {}, "select": {}, "with": {}}

// stripComments removes Go and SQL comments from schema source so prose that
// mentions CREATE TABLE in a comment mints no relation.
func stripComments(text string) string {
	return lineComment.ReplaceAllString(blockComment.ReplaceAllString(text, " "), "")
}

// KnownRelations returns the tables and views the schema creates, read from the
// CREATE statements in the SQL migrations and Go schema constants under root
// (the storage/postgres tree). Names are lower-case, without a public prefix.
func KnownRelations(root string) (map[string]struct{}, error) {
	known := map[string]struct{}{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		isSchemaFile := strings.HasSuffix(path, ".sql") || strings.HasSuffix(path, ".go")
		if entry.IsDir() || strings.HasSuffix(path, "_test.go") || !isSchemaFile {
			return nil
		}
		// #nosec G122 G304 -- path comes from walking root, the repository's storage/postgres tree that the audit test passes in; the walk is read-only and no caller supplies a path outside it
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range createRelation.FindAllStringSubmatch(stripComments(string(raw)), -1) {
			name := strings.TrimPrefix(strings.ToLower(match[1]), "public.")
			if _, keyword := createClauseWords[name]; keyword {
				continue
			}
			known[name] = struct{}{}
		}
		return nil
	})
	return known, err
}

// Census walks the non-test Go files under root and returns, per package
// directory (relative to root, slash-separated), the stores its SQL string
// literals read. It is the static half of the audit: it needs no probe, so a
// package cannot hide a read by not writing one. It over-approximates, because
// a literal cannot say which capability it serves; the audit compares a
// package's census to the union of its capabilities' declarations.
//
// known is the set of tables and views the schema creates (see
// KnownRelations); a relation outside it is a CTE alias or a word in prose and
// is ignored. A fact_records read whose fragment names no kind takes the fact
// kinds the package defines as literals; with none, it lands in Unresolved.
func Census(root string, known map[string]struct{}) (map[string]Used, error) {
	perPackage := map[string][]literal{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		relDir, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		key := filepath.ToSlash(relDir)
		ast.Inspect(parsed, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			perPackage[key] = append(perPackage[key], literal{file: filepath.Base(path), text: text})
			return true
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Used, len(perPackage))
	for pkg, literals := range perPackage {
		used := censusPackage(literals, known)
		if len(used.Stores) > 0 || len(used.Unresolved) > 0 {
			out[pkg] = used
		}
	}
	return out, nil
}

type literal struct{ file, text string }

func censusPackage(literals []literal, known map[string]struct{}) Used {
	var kinds []string
	seenKind := map[string]struct{}{}
	ctes := map[string]struct{}{}
	for _, lit := range literals {
		for _, match := range cteName.FindAllStringSubmatch(lit.text, -1) {
			ctes[strings.ToLower(match[1])] = struct{}{}
		}
		if isFactKindLiteral(lit.text) {
			if _, ok := seenKind[lit.text]; !ok {
				seenKind[lit.text] = struct{}{}
				kinds = append(kinds, lit.text)
			}
		}
	}
	sort.Strings(kinds)
	used := Used{Stores: map[string]string{}}
	for _, lit := range literals {
		if !sqlFragment.MatchString(lit.text) {
			if sqlFragmentHint.MatchString(lit.text) {
				if name := knownRelationNamed(lit.text, known, ctes); name != "" {
					used.Unresolved = append(used.Unresolved, lit.file+": the census fragment gate skipped a read of known relation "+name+": "+firstLine(lit.text))
				}
			}
			continue
		}
		if knownRelationNamed(lit.text, known, ctes) == "" {
			continue
		}
		fragment := Used{Stores: map[string]string{}}
		classifyOne(Statement{SQL: lit.text}, censusScope{census: true, fallbackKinds: kinds, ctes: ctes, known: known}, &fragment)
		for store, evidence := range fragment.Stores {
			add(&used, store, lit.file+": "+evidence)
		}
		for _, reason := range fragment.Unresolved {
			used.Unresolved = append(used.Unresolved, lit.file+": "+reason)
		}
	}
	sort.Strings(used.Unresolved)
	return used
}

// knownRelationNamed returns the first store-bearing relation a literal
// names as a FROM or JOIN item: a table or view the schema creates (known),
// a relation the classifier aliases to a read table, or fact_records. For a
// FROM list it walks comma-separated items only while every preceding item is
// a recognized non-store SQL source (a CTE, structural table, system catalog,
// call-shaped name (`name(`), or parenthesized subquery), so prose commas after an
// unrecognized noun ("copied from the store, repository_retirements, ...")
// never chase across English text while SQL FROM lists whose leading item is
// non-store-bearing (e.g. "FROM ingestion_scopes s, fact_records f") still
// reach every later item. A CTE-bound or structural name never counts as
// store-bearing itself: it yields no store token, so a shape-skipped CTE read
// skips nothing, and the scan skips such a name in the same order attribute
// does. It is the one helper behind both gate stages: admission classifies a
// gate-passing literal only when it names one, and the net fails a
// gate-failing literal that names one. The masked view keeps a keyword inside
// a quoted string from reading as SQL; a fragment the scrubber cannot read
// falls back to the raw text, as classifyOne does.
func knownRelationNamed(text string, known, ctes map[string]struct{}) string {
	_, masked, err := scrub(text)
	if err != nil {
		masked = text
	}
	masked = blankNonClauseFrom(masked)
	scopes, _ := cteScopes(masked)
	for _, loc := range fromOrJoin.FindAllStringIndex(masked, -1) {
		isFrom := strings.EqualFold(masked[loc[0]:loc[1]], "from")
		pos := loc[1]
		for {
			refs, end, problem := parseRelationItem(masked, pos)
			if problem != "" {
				break
			}
			// A parenthesized subquery returns no refs and no problem; it is a
			// valid SQL FROM source. For non-empty refs (single item or
			// parenthesized join list), every ref must be a recognized
			// non-store SQL source before comma-chasing inspects later items.
			sqlSource := true
			for _, ref := range refs {
				name := strings.TrimPrefix(ref.name, "public.")
				if _, ok := relationAliases[name]; ok {
					return name
				}
				if !strings.Contains(ref.name, ".") && inScope(scopes[name], ref.pos) {
					continue
				}
				if _, ok := ctes[name]; ok {
					continue
				}
				if ref.isFunction {
					continue
				}
				if _, ok := sqlWords[name]; ok {
					sqlSource = false
					continue
				}
				if _, ok := structuralTables[name]; ok {
					continue
				}
				if isSystemCatalog(name) {
					continue
				}
				if name == factRecordsTable {
					return name
				}
				if _, ok := known[name]; ok {
					return name
				}
				sqlSource = false
			}
			if !isFrom || !sqlSource {
				break
			}
			next, ok := nextFromItem(masked, end)
			if !ok {
				break
			}
			pos = next
		}
	}
	return ""
}
