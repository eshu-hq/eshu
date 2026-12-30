// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	contractcanonical "github.com/eshu-hq/eshu/go/internal/contract/canonical"
)

// sweepDirs are the production trees, relative to the go/ module root, whose
// non-test Go string literals can carry graph write Cypher. The sweep covers
// deployed write paths only; sweepSkipsDir removes the cmd tools that are not
// deployed.
var sweepDirs = []string{"internal/storage", "internal/reducer", "internal/projector", "internal/collector", "cmd"}

// sweepMinCandidates is the floor on indexed-write literals the sweep must
// examine. The tree held 94 when it was written and 104 after the #11161
// advisory statements; the floor sits just under that so a candidate detector
// that silently stops reading a few literals still fails the sweep.
const sweepMinCandidates = 100

// sweepSkipsDir reports whether rel, a directory relative to the go/ module
// root, is a cmd gate tool: a command named *-gate or *-gates is a test or
// benchmark harness that seeds a throwaway store to verify the platform (the
// read-API latency gate, the golden corpus gate). It is not a deployed write
// path, so the sweep does not read its literals. The rule is the repository's
// gate naming convention, not a list of files, so a new gate needs no entry and
// a service that is not named as a gate is always scanned.
func sweepSkipsDir(rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 || parts[0] != "cmd" {
		return false
	}
	return strings.HasSuffix(parts[1], "-gate") || strings.HasSuffix(parts[1], "-gates")
}

var (
	sweepWriteKeyword = regexp.MustCompile(`(?i)\b(?:MERGE|CREATE|SET)\b`)
	sweepDDL          = regexp.MustCompile(`(?i)\bCREATE\s+(?:CONSTRAINT|INDEX|FULLTEXT|TEXT\s+INDEX|RANGE\s+INDEX|POINT\s+INDEX|VECTOR\s+INDEX|LOOKUP\s+INDEX)\b`)
	sweepFormatVerb   = regexp.MustCompile(`%(?:\[\d+\])?[sdqv]`)
	sweepClauseSplit  = regexp.MustCompile(`(?i)\b(?:OPTIONAL\s+MATCH|DETACH\s+DELETE|ON\s+CREATE|ON\s+MATCH|ORDER\s+BY|MATCH|MERGE|CREATE|SET|WHERE|WITH|UNWIND|RETURN|DELETE|REMOVE|FOREACH|CALL|UNION|LIMIT|SKIP|YIELD)\b`)
	sweepNodeBinding  = regexp.MustCompile("\\(\\s*([^\\s:(){}\\[\\]]+)\\s*:\\s*`?(\\w+)`?")
	sweepLabelToken   = regexp.MustCompile("[^:]:\\s*`?(\\w+)`?")
	sweepNested       = regexp.MustCompile(`\{[^{}]*\}|\[[^\[\]]*\]`)
	sweepRelVar       = regexp.MustCompile(`\[\s*([^\s:\]{]+)\s*[:\]{]`)
	sweepSetTarget    = regexp.MustCompile(`(?:^|,)\s*([^\s.,=+:]+)\s*(?:\.\w+\s*\+?=|\+?=)`)
)

// sweepWritesIndexedLabel reports whether the literal writes a node of a
// schema-indexed label: a MERGE or CREATE pattern names one, or a SET targets
// a variable MATCHed as one. It reads the text with its own regexes rather
// than the analyzer's, so a shape the analyzer misses still counts. A
// relationship-only MERGE over MATCHed endpoints names no schema label in a
// write clause and SETs only relationship variables, so it does not count. A
// SET that only adds a label, or a REMOVE, assigns no property value: there is
// no new indexed value to measure, so a label-only migration does not count
// either. Only SET var.prop = value, SET var = map, and SET var += map count.
// Format verbs are filled with a schema label, the shape every %s label
// template takes.
func sweepWritesIndexedLabel(text string) bool {
	text = sweepFormatVerb.ReplaceAllString(text, "Function")
	if !sweepWriteKeyword.MatchString(text) || sweepDDL.MatchString(text) {
		return false
	}
	byLabel := SchemaIndexKeysByLabel()
	bound := map[string]string{} // variable -> schema label
	for _, m := range sweepNodeBinding.FindAllStringSubmatch(text, -1) {
		if _, ok := byLabel[m[2]]; ok {
			bound[m[1]] = m[2]
		}
	}
	rels := map[string]bool{}
	for _, m := range sweepRelVar.FindAllStringSubmatch(text, -1) {
		rels[m[1]] = true
	}

	locs := sweepClauseSplit.FindAllStringIndex(text, -1)
	for i, loc := range locs {
		word := strings.ToUpper(strings.Join(strings.Fields(text[loc[0]:loc[1]]), " "))
		if word != "MERGE" && word != "CREATE" && word != "SET" {
			continue
		}
		end := len(text)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		region := text[loc[1]:end]
		if word == "SET" {
			for _, m := range sweepSetTarget.FindAllStringSubmatch(region, -1) {
				if _, node := bound[m[1]]; node && !rels[m[1]] {
					return true
				}
			}
			continue
		}
		for prev := ""; prev != region; {
			prev, region = region, sweepNested.ReplaceAllString(region, " ")
		}
		for _, w := range sweepLabelToken.FindAllStringSubmatch(region, -1) {
			if _, ok := byLabel[w[1]]; ok {
				return true
			}
		}
	}
	return false
}

// sweepFinding is one literal that writes an indexed label the guard does not
// fully read.
type sweepFinding struct {
	file, head, problem string
}

func (f sweepFinding) String() string { return fmt.Sprintf("%s: %s: %q", f.file, f.problem, f.head) }

// sweepIndexedWrites parses every non-test Go file under root/dirs and returns
// the string literals that write a schema-indexed label but are not fully
// read by the guard, and the number of indexed-write literals it examined. A
// literal the analyzer binds to no indexed-property write is a finding unless
// the plan carries the bound-non-key verdict (a keyed MATCH that SETs only
// non-key properties: read, and it can create no index key); any unanalyzed
// report is a finding either way. A
// literal built from package-level string constants (Base + "\nMERGE ...") is
// folded first, so the sweep reads the whole statement the executor sees.
func sweepIndexedWrites(t *testing.T, root string, dirs []string) (findings []sweepFinding, candidates int) {
	t.Helper()
	type parsedFile struct {
		rel  string
		dir  string
		fset *token.FileSet
		file *ast.File
	}
	var files []parsedFile
	for _, dir := range dirs {
		err := filepath.Walk(filepath.Join(root, dir), func(path string, info os.FileInfo, err error) error {
			rel, _ := filepath.Rel(root, path)
			if err == nil && info.IsDir() && sweepSkipsDir(rel) {
				return filepath.SkipDir
			}
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			fset := token.NewFileSet()
			file, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				t.Fatalf("parse %s: %v", rel, perr)
			}
			files = append(files, parsedFile{rel: rel, dir: filepath.Dir(rel), fset: fset, file: file})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}

	consts := map[string]map[string]string{} // package dir -> const name -> value
	resolver := func(dir string) func(string) (string, bool) {
		return func(name string) (string, bool) { v, ok := consts[dir][name]; return v, ok }
	}
	for pass := 0; pass < 6; pass++ {
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					vs := spec.(*ast.ValueSpec)
					if len(vs.Names) != 1 || len(vs.Values) != 1 {
						continue
					}
					if text, ok := foldStringLiteral(vs.Values[0], resolver(pf.dir)); ok {
						if consts[pf.dir] == nil {
							consts[pf.dir] = map[string]string{}
						}
						consts[pf.dir][vs.Names[0].Name] = text
					}
				}
			}
		}
	}

	for _, pf := range files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			if _, isIdent := n.(*ast.Ident); isIdent {
				return true
			}
			text, ok := foldStringLiteral(n, resolver(pf.dir))
			if !ok {
				return true
			}
			if !sweepWritesIndexedLabel(text) {
				return false
			}
			candidates++
			plan := analyzeIndexWrites(sweepFormatVerb.ReplaceAllString(text, "Function"))
			problem := sweepProblem(plan)
			if problem == "" {
				return false
			}
			head := strings.Join(strings.Fields(text), " ")
			if len(head) > 160 {
				head = head[:160]
			}
			findings = append(findings, sweepFinding{file: fmt.Sprintf("%s:%d", pf.rel, pf.fset.Position(n.Pos()).Line), head: head, problem: problem})
			return false
		})
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].file < findings[j].file })
	return findings, candidates
}

// sweepProblem is the sweep's verdict on one analyzed candidate literal: empty
// when the guard reads every write, otherwise what it missed. Any unanalyzed
// entry is a finding even when the statement also carries a bound-non-key
// verdict; the analyzer withholds that verdict then, and this order keeps the
// sweep loud if it ever does not.
func sweepProblem(plan *indexWritePlan) string {
	switch {
	case len(plan.unanalyzed) > 0:
		return fmt.Sprintf("guard reports %+v", plan.unanalyzed)
	case len(plan.vars) == 0 && !plan.boundNonKeyOnly:
		return "writes an indexed label but the guard binds no write"
	}
	return ""
}

// foldStringLiteral returns the value of a string literal, a package-level
// string constant resolve knows, or a + chain of them.
func foldStringLiteral(n ast.Node, resolve func(string) (string, bool)) (string, bool) {
	switch x := n.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.Ident:
		return resolve(x.Name)
	case *ast.ParenExpr:
		return foldStringLiteral(x.X, resolve)
	case *ast.CallExpr:
		// strings.Join(labels, "|") splices a named label list into a
		// statement (the Rationale EXPLAINS writer). Read it as a %s slot, the
		// same placeholder the sweep already fills with a schema label, so the
		// statement is analyzed whole instead of as detached fragments. The
		// fold assumes the list holds labels: a Join that splices a clause or
		// property map would be read as a label here. Only a named list
		// (identifier or selector) folds; a Join over inline literals is
		// statement text itself, so it is left for the walk to descend into
		// and judge, never pruned.
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Join" && len(x.Args) > 0 {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "strings" {
				switch x.Args[0].(type) {
				case *ast.Ident, *ast.SelectorExpr:
					return "%s", true
				}
			}
		}
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, lok := foldStringLiteral(x.X, resolve)
		r, rok := foldStringLiteral(x.Y, resolve)
		return l + r, lok && rok
	}
	return "", false
}

// TestProductionCypherLiteralsAreGuarded is the sweep behind #7058 review N1:
// every string literal in the production write paths that writes a
// schema-indexed label must produce a guard plan with no unanalyzed report,
// so a new writer shape the analyzer cannot read fails here instead of
// reviving the oversized-key failure on Neo4j with no signal.
func TestProductionCypherLiteralsAreGuarded(t *testing.T) {
	findings, candidates := sweepIndexedWrites(t, filepath.Join("..", ".."), sweepDirs)
	// The reviewed tree has well over sweepMinCandidates indexed writers; a
	// far smaller count means the sweep stopped reading them (wrong root,
	// changed layout), which would make a clean result vacuous.
	if candidates < sweepMinCandidates {
		t.Fatalf("sweep examined %d indexed-write literals, want at least %d", candidates, sweepMinCandidates)
	}
	t.Logf("sweep examined %d indexed-write literals", candidates)
	for _, f := range findings {
		t.Errorf("unguarded indexed write: %s", f)
	}
}

// TestSweepFlagsSeededViolations proves the sweep can fail: a planted writer
// whose shape the guard cannot read is found, while recognized shapes,
// relationship-only MERGEs, and DDL are not.
func TestSweepFlagsSeededViolations(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, "internal", "storage", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package storage\n\nconst q = "+strconv.Quote(body)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nested.go", "UNWIND $rows AS row\nUNWIND row.params AS p\nMERGE (x:Parameter {name: p.name, path: row.file_path, function_line_number: 1})")
	write("accent.go", "UNWIND $rows AS row\nMERGE (módulo:Module {name: row.name})")
	write("template.go", "UNWIND $rows AS row\nMERGE (n:%s {uid: row.entity_id})\nSET n += row.props")
	write("recognized.go", "unwind $rows as row\nmerge (m:`Module` {name: row.name})")
	write("relationship.go", "UNWIND $rows AS row\nMATCH (p:Directory {path: row.parent})\nMATCH (d:Directory {path: row.path})\nMERGE (p)-[rel:CONTAINS]->(d)\nSET rel.generation_id = row.generation_id")
	write("ddl.go", "CREATE CONSTRAINT module_name IF NOT EXISTS FOR (m:Module) REQUIRE m.name IS UNIQUE")

	findings, _ := sweepIndexedWrites(t, root, []string{"internal/storage"})
	got := map[string]bool{}
	for _, f := range findings {
		got[filepath.Base(strings.SplitN(f.file, ":", 2)[0])] = true
	}
	for _, name := range []string{"nested.go", "accent.go"} {
		if !got[name] {
			t.Errorf("seeded violation %s not found; findings = %v", name, findings)
		}
	}
	for _, name := range []string{"template.go", "recognized.go", "relationship.go", "ddl.go"} {
		if got[name] {
			t.Errorf("%s flagged, want clean; findings = %v", name, findings)
		}
	}
}

// TestSweepReadsJoinedLabelTemplateWhole proves the sweep reads a statement
// assembled with strings.Join over a label list (the shape of the Rationale
// EXPLAINS writer) as one statement, the way the executor sees it. Read
// fragment-wise, the tail literal loses the UNWIND that binds row and a
// correctly guarded writer is reported as unresolved; a genuinely unreadable
// shape in the same construction must still be flagged.
func TestSweepReadsJoinedLabelTemplateWhole(t *testing.T) {
	root := t.TempDir()
	write := func(name, decl string) {
		t.Helper()
		path := filepath.Join(root, "internal", "storage", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		src := "package storage\n\nimport \"strings\"\n\nvar labels = []string{\"Function\", \"Class\"}\n\n" + decl + "\n"
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("joined_ok.go", "var q = `UNWIND $rows AS row\nMATCH (t:` + strings.Join(labels, \"|\") + ` {uid: row.target})\nMERGE (m:Module {name: row.name})\nMERGE (m)-[:EXPLAINS]->(t)`")
	write("joined_bad.go", "var q = `UNWIND $rows AS row\nUNWIND row.params AS p\nMATCH (t:` + strings.Join(labels, \"|\") + ` {uid: row.target})\nMERGE (x:Parameter {name: p.name, path: row.file_path, function_line_number: 1})`")

	write("joined_literals_bad.go", "var q = strings.Join([]string{\"UNWIND $rows AS row\", \"UNWIND row.params AS p\", \"MERGE (x:Parameter {name: p.name, path: row.file_path, function_line_number: 1})\"}, \"\\n\")")

	findings, _ := sweepIndexedWrites(t, root, []string{"internal/storage"})
	got := map[string]bool{}
	for _, f := range findings {
		got[filepath.Base(strings.SplitN(f.file, ":", 2)[0])] = true
	}
	if !got["joined_literals_bad.go"] {
		t.Errorf("joined_literals_bad.go not flagged: a Join of statement literals must still be read; findings = %v", findings)
	}
	if got["joined_ok.go"] {
		t.Errorf("joined_ok.go flagged, want clean; findings = %v", findings)
	}
	if !got["joined_bad.go"] {
		t.Errorf("joined_bad.go not flagged; findings = %v", findings)
	}
}

// writeSweepLiteral plants a one-literal Go file at root/rel so a sweep test
// can decide, per directory, whether the sweep reads or skips it.
func writeSweepLiteral(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package p\n\nconst q = " + strconv.Quote(body) + "\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sweepFlaggedFiles returns the base names of the files the sweep flags under
// root/dirs.
func sweepFlaggedFiles(t *testing.T, root string, dirs []string) map[string]bool {
	t.Helper()
	findings, _ := sweepIndexedWrites(t, root, dirs)
	got := map[string]bool{}
	for _, f := range findings {
		got[filepath.Base(strings.SplitN(f.file, ":", 2)[0])] = true
	}
	return got
}

// TestSweepClassifiesLabelOnlyWritesClean proves a statement whose only writes
// add or remove labels assigns no property value, so it has no indexed value
// to measure and needs no exception, while a label SET that also assigns an
// indexed property is still read and flagged when the guard cannot read it.
func TestSweepClassifiesLabelOnlyWritesClean(t *testing.T) {
	root := t.TempDir()
	dir := "internal/storage/"
	writeSweepLiteral(t, root, dir+"label_migration.go",
		"MATCH (r:TerraformResource {uid: row.uid}) SET r:TerraformStateResource REMOVE r:TerraformResource")
	writeSweepLiteral(t, root, dir+"label_set_only.go",
		"MATCH (m:Module {name: $name}) SET m:Reviewed")
	writeSweepLiteral(t, root, dir+"label_and_property.go",
		"UNWIND $rows AS row\nUNWIND row.params AS p\nMATCH (x:Parameter {path: row.file_path})\nSET x:Tagged, x.name = p.name")
	writeSweepLiteral(t, root, dir+"property_only.go",
		"UNWIND $rows AS row\nUNWIND row.params AS p\nMATCH (x:Parameter {path: row.file_path})\nSET x.name = p.name")

	got := sweepFlaggedFiles(t, root, []string{"internal/storage"})
	for _, name := range []string{"label_migration.go", "label_set_only.go"} {
		if got[name] {
			t.Errorf("%s flagged, want clean: a label-only write assigns no property value", name)
		}
	}
	for _, name := range []string{"label_and_property.go", "property_only.go"} {
		if !got[name] {
			t.Errorf("%s not flagged: a property SET on an indexed key must still be read", name)
		}
	}
}

// TestSweepFlagsIndexedCreateInProductionDir proves a CREATE that assigns an
// indexed property is flagged in a production tree, including the exact
// literal the latency gate seeder uses, so excluding that tool is a scope
// decision and not a blind spot in the classifier.
func TestSweepFlagsIndexedCreateInProductionDir(t *testing.T) {
	root := t.TempDir()
	writeSweepLiteral(t, root, "internal/storage/seed.go", "UNWIND $rows AS row CREATE (n:%s { %s })")
	writeSweepLiteral(t, root, "cmd/reducer/seed.go", "UNWIND $rows AS row CREATE (n:%s { %s })")

	findings, _ := sweepIndexedWrites(t, root, []string{"internal/storage", "cmd"})
	got := map[string]bool{}
	for _, f := range findings {
		got[strings.SplitN(f.file, ":", 2)[0]] = true
	}
	for _, rel := range []string{"internal/storage/seed.go", "cmd/reducer/seed.go"} {
		if !got[rel] {
			t.Errorf("%s not flagged; findings = %v", rel, findings)
		}
	}
}

// TestSweepSkipsCmdGateTools proves the sweep covers deployed write paths
// only: a cmd tool named as a gate (a test or benchmark harness that seeds a
// throwaway store) is not scanned, while a service directly beside it is.
func TestSweepSkipsCmdGateTools(t *testing.T) {
	root := t.TempDir()
	const create = "UNWIND $rows AS row CREATE (n:%s { %s })"
	writeSweepLiteral(t, root, "cmd/sample-latency-gate/seed_graph.go", create)
	writeSweepLiteral(t, root, "cmd/golden-corpus-gate/seed.go", create)
	writeSweepLiteral(t, root, "cmd/ci-gates/seed.go", create)
	writeSweepLiteral(t, root, "cmd/reducer/seed.go", create)

	findings, candidates := sweepIndexedWrites(t, root, []string{"cmd"})
	got := map[string]bool{}
	for _, f := range findings {
		got[strings.SplitN(f.file, ":", 2)[0]] = true
	}
	for _, rel := range []string{"cmd/sample-latency-gate/seed_graph.go", "cmd/golden-corpus-gate/seed.go", "cmd/ci-gates/seed.go"} {
		if got[rel] {
			t.Errorf("%s scanned, want skipped as a gate tool", rel)
		}
	}
	if !got["cmd/reducer/seed.go"] {
		t.Errorf("cmd/reducer/seed.go not flagged; findings = %v", findings)
	}
	if candidates != 1 {
		t.Errorf("candidates = %d, want 1 (only the service literal)", candidates)
	}

	// The nested go/tools tree is outside sweepDirs: a latencygate seeder
	// literal planted at the go/-relative tools path is never read, while a
	// production literal beside it in the same root still is.
	toolsRoot := t.TempDir()
	for _, dir := range sweepDirs {
		if err := os.MkdirAll(filepath.Join(toolsRoot, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSweepLiteral(t, toolsRoot, "tools/internal/latencygate/seed_graph.go", create)
	writeSweepLiteral(t, toolsRoot, "internal/storage/seed.go", create)
	toolsFindings, toolsCandidates := sweepIndexedWrites(t, toolsRoot, sweepDirs)
	toolsGot := map[string]bool{}
	for _, f := range toolsFindings {
		toolsGot[strings.SplitN(f.file, ":", 2)[0]] = true
	}
	if toolsGot["tools/internal/latencygate/seed_graph.go"] {
		t.Errorf("tools/internal/latencygate/seed_graph.go scanned, want omitted by sweepDirs; findings = %v", toolsFindings)
	}
	if !toolsGot["internal/storage/seed.go"] {
		t.Errorf("internal/storage/seed.go not flagged in sweepDirs control; findings = %v", toolsFindings)
	}
	if toolsCandidates != 1 {
		t.Errorf("tools candidates = %d, want 1 (only the production literal)", toolsCandidates)
	}
}

// semanticFunctionShape mirrors the reducer semantic-entity legacy-rows
// Function upsert (storage/cypher semanticFunctionUpsertCypher), the path
// that bypassed the canonical guard on Neo4j (#7058 review F1).
const semanticFunctionShape = `UNWIND $rows AS row
MATCH (f:File {path: row.file_path})
MERGE (n:Function {uid: row.entity_id})
SET n.id = row.entity_id,
    n.name = row.entity_name,
    n.path = row.file_path,
    n.line_number = row.start_line,
    n.semantic_kind = coalesce(row.semantic_kind, row.entity_type),
    n.evidence_source = row.evidence_source
MERGE (f)-[:CONTAINS]->(n)`

func functionRow(id, name, path string) map[string]any {
	return map[string]any{
		"entity_id": id, "entity_name": name, "file_path": path,
		"start_line": 1, "repo_id": "repo-1",
	}
}

func rowIDs(t *testing.T, params map[string]any) []string {
	t.Helper()
	var ids []string
	switch rows := params["rows"].(type) {
	case []map[string]any:
		for _, r := range rows {
			ids = append(ids, fmt.Sprint(r["entity_id"]))
		}
	case []any:
		for _, r := range rows {
			ids = append(ids, fmt.Sprint(r.(map[string]any)["entity_id"]))
		}
	default:
		t.Fatalf("rows param type %T", params["rows"])
	}
	return ids
}

func TestGuardIndexKeyWritesDropsOversizedSemanticFunctionRow(t *testing.T) {
	t.Parallel()

	params := map[string]any{"rows": []map[string]any{
		functionRow("ok", "handler", "src/a.go"),
		functionRow("big-name", strings.Repeat("n", 9000), "src/b.go"),
		// 4000 + 4001 bytes: each slot alone is fine, the composite
		// (name, path, line_number) key is not.
		functionRow("big-composite", strings.Repeat("n", 4000), strings.Repeat("p", 4001)),
		functionRow("at-limit", strings.Repeat("n", 4000), strings.Repeat("p", 4000)),
	}}

	out, dropped, skip := GuardIndexKeyWrites(semanticFunctionShape, params)
	if skip {
		t.Fatal("skip = true, want row-level drops only")
	}
	if got, want := rowIDs(t, out), []string{"ok", "at-limit"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("kept rows = %v, want %v", got, want)
	}
	if len(dropped) != 2 {
		t.Fatalf("dropped = %d records, want 2: %+v", len(dropped), dropped)
	}
	if d := dropped[0]; d.Label != "Function" || d.Property != "name" || d.KeyBytes != 9008 || d.EntityID != "big-name" || d.RepoID != "repo-1" {
		t.Fatalf("dropped[0] = %+v, want Function/name 9008 bytes for big-name", d)
	}
	if d := dropped[1]; d.Property != "path" || d.KeyBytes != 8001 || len(d.ValuePrefix) > 64 {
		t.Fatalf("dropped[1] = %+v, want path-dominated 8001-byte composite", d)
	}
	if n := len(params["rows"].([]map[string]any)); n != 4 {
		t.Fatalf("caller rows mutated: len = %d, want 4", n)
	}
}

func TestGuardIndexKeyWritesReturnsInputWhenNothingOversized(t *testing.T) {
	t.Parallel()

	params := map[string]any{"rows": []map[string]any{functionRow("a", "f", "p")}}
	out, dropped, skip := GuardIndexKeyWrites(semanticFunctionShape, params)
	if skip || len(dropped) != 0 {
		t.Fatalf("skip=%v dropped=%v, want neither", skip, dropped)
	}
	if reflect.ValueOf(out).Pointer() != reflect.ValueOf(params).Pointer() {
		t.Fatal("params map copied although nothing was dropped")
	}
}

func TestGuardIndexKeyWritesInlineMergeMapAndAnyRows(t *testing.T) {
	t.Parallel()

	cypher := `UNWIND $rows AS row
MATCH (f:File {path: row.file_path})
MERGE (m:Module {name: row.module_name})
MERGE (f)-[:IMPORTS]->(m)`
	params := map[string]any{"rows": []any{
		map[string]any{"entity_id": "keep", "module_name": "fmt", "file_path": strings.Repeat("p", 9000)},
		map[string]any{"entity_id": "drop", "module_name": strings.Repeat("m", 8001), "file_path": "a.go"},
	}}
	out, dropped, _ := GuardIndexKeyWrites(cypher, params)
	// The oversized File path sits in a MATCH anchor, which is a lookup and
	// never an index write, so that row stays.
	if got, want := rowIDs(t, out), []string{"keep"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("kept rows = %v, want %v (dropped %+v)", got, want, dropped)
	}
	if len(dropped) != 1 || dropped[0].Label != "Module" || dropped[0].Property != "name" {
		t.Fatalf("dropped = %+v, want one Module/name", dropped)
	}
}

func TestGuardIndexKeyWritesMapMergeCoversCompositeKind(t *testing.T) {
	t.Parallel()

	// K8sResource keys on (name, kind, path, line_number); kind and name come
	// through a property map, as the canonical entity writer does.
	cypher := `UNWIND $rows AS row
MERGE (n:K8sResource {uid: row.entity_id})
SET n += row.props, n.path = row.file_path`
	params := map[string]any{"rows": []map[string]any{
		{"entity_id": "drop", "file_path": strings.Repeat("p", 7900), "props": map[string]any{"name": "svc", "kind": strings.Repeat("k", 200)}},
		{"entity_id": "keep", "file_path": strings.Repeat("p", 7900), "props": map[string]any{"name": "svc", "kind": "Service"}},
	}}
	out, dropped, _ := GuardIndexKeyWrites(cypher, params)
	if got, want := rowIDs(t, out), []string{"keep"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("kept rows = %v, want %v (dropped %+v)", got, want, dropped)
	}
}

func TestGuardIndexKeyWritesIgnoresWhereComparisons(t *testing.T) {
	t.Parallel()

	cypher := `UNWIND $rows AS row
MATCH (n:Function)
WHERE n.name = row.entity_name
SET n.touched = true`
	params := map[string]any{"rows": []map[string]any{functionRow("a", strings.Repeat("n", 9000), "p")}}
	if _, dropped, skip := GuardIndexKeyWrites(cypher, params); skip || len(dropped) != 0 {
		t.Fatalf("WHERE comparison treated as a write: skip=%v dropped=%+v", skip, dropped)
	}
}

func TestGuardIndexKeyWritesSkipsScalarStatement(t *testing.T) {
	t.Parallel()

	cypher := `MERGE (s:TerraformStateResource {uid: $uid}) SET s.address = $address`
	_, dropped, skip := GuardIndexKeyWrites(cypher, map[string]any{"uid": "u", "address": strings.Repeat("a", 8001)})
	if !skip || len(dropped) != 1 || dropped[0].Property != "address" {
		t.Fatalf("skip=%v dropped=%+v, want skip with one TerraformStateResource/address", skip, dropped)
	}
	_, _, skip = GuardIndexKeyWrites(cypher, map[string]any{"uid": "u", "address": strings.Repeat("a", 8000)})
	if skip {
		t.Fatal("8000-byte address skipped, want kept at the limit")
	}
}

func TestGuardIndexKeyWritesSumsConcatenation(t *testing.T) {
	t.Parallel()

	cypher := `UNWIND $rows AS row
MERGE (m:Module {name: row.prefix + row.suffix})`
	params := map[string]any{"rows": []map[string]any{{"prefix": strings.Repeat("a", 4001), "suffix": strings.Repeat("b", 4000)}}}
	if _, dropped, _ := GuardIndexKeyWrites(cypher, params); len(dropped) != 1 {
		t.Fatalf("dropped = %+v, want the 8001-byte concatenation dropped", dropped)
	}
}

// TestGuardIndexKeyWritesCoversEverySchemaKey drives one synthetic write per
// schema index key and requires the guard to drop it once the key exceeds the
// bound. It fails when a schema key exists that the guard cannot see.
func TestGuardIndexKeyWritesCoversEverySchemaKey(t *testing.T) {
	t.Parallel()

	keys, err := SchemaIndexKeys()
	if err != nil {
		t.Fatalf("SchemaIndexKeys() error = %v", err)
	}
	for _, key := range keys {
		sets := make([]string, 0, len(key.Properties))
		row := map[string]any{}
		for i, prop := range key.Properties {
			field := fmt.Sprintf("f%d", i)
			sets = append(sets, fmt.Sprintf("n.%s = row.%s", prop, field))
			row[field] = strings.Repeat("x", MaxIndexKeyBytes/len(key.Properties)+1)
		}
		cypher := fmt.Sprintf("UNWIND $rows AS row\nMERGE (n:%s {uid: row.uid})\nSET %s", key.Label, strings.Join(sets, ",\n    "))
		if key.IsRelationship {
			cypher = fmt.Sprintf("UNWIND $rows AS row\nMATCH (a {uid: row.a}), (b {uid: row.b})\nMERGE (a)-[n:%s]->(b)\nSET %s", key.Label, strings.Join(sets, ",\n    "))
		}
		_, dropped, _ := GuardIndexKeyWrites(cypher, map[string]any{"rows": []map[string]any{row}})
		if len(dropped) != 1 {
			t.Errorf("index %s on %s%v: dropped = %d, want 1", key.Name, key.Label, key.Properties, len(dropped))
		}
	}
}

func TestUnanalyzedIndexWritesReportsIndexedRelationshipShapes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cypher string
		want   UnanalyzedIndexWrite
	}{
		{
			name:   "unparsed_write_in_rel_map",
			cypher: "UNWIND $rows AS row\nMATCH (a {uid: row.a}), (b {uid: row.b})\nMERGE (a)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE {bad_entry}]->(b)",
			want:   UnanalyzedIndexWrite{Label: "SECRETS_IAM_ASSUMES_IAM_ROLE", Reason: UnanalyzedReasonUnparsedWrite},
		},
		{
			name:   "unresolved_value_on_indexed_rel_prop",
			cypher: "UNWIND $rows AS row\nMATCH (a {uid: row.a}), (b {uid: row.b})\nMERGE (a)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE]->(b)\nSET rel.scope_id = unknown_var",
			want:   UnanalyzedIndexWrite{Label: "SECRETS_IAM_ASSUMES_IAM_ROLE", Reason: UnanalyzedReasonUnresolvedValue},
		},
		{
			name:   "unbound_rel_type_with_pipe_alternation",
			cypher: "UNWIND $rows AS row\nMATCH (a {uid: row.a}), (b {uid: row.b})\nCREATE (a)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE|OTHER]->(b)",
			want:   UnanalyzedIndexWrite{Label: "SECRETS_IAM_ASSUMES_IAM_ROLE", Reason: UnanalyzedReasonUnboundLabel},
		},
		{
			name:   "unbound_rel_type_after_pipe_alternation",
			cypher: "UNWIND $rows AS row\nMATCH (a {uid: row.a}), (b {uid: row.b})\nCREATE (a)-[rel:OTHER|SECRETS_IAM_ASSUMES_IAM_ROLE]->(b)",
			want:   UnanalyzedIndexWrite{Label: "SECRETS_IAM_ASSUMES_IAM_ROLE", Reason: UnanalyzedReasonUnboundLabel},
		},
		{
			name:   "unbound_rel_type_after_pipe_backticked",
			cypher: "UNWIND $rows AS row\nMATCH (a {uid: row.a}), (b {uid: row.b})\nCREATE (a)-[rel:OTHER|`SECRETS_IAM_ASSUMES_IAM_ROLE`]->(b)",
			want:   UnanalyzedIndexWrite{Label: "SECRETS_IAM_ASSUMES_IAM_ROLE", Reason: UnanalyzedReasonUnboundLabel},
		},
		{
			name:   "match_pipe_alternated_rel_unresolved_set",
			cypher: "MATCH (a)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE|OTHER]->(b)\nSET rel.scope_id = unknown_var",
			want:   UnanalyzedIndexWrite{Label: "SECRETS_IAM_ASSUMES_IAM_ROLE", Reason: UnanalyzedReasonUnresolvedValue},
		},
		{
			name:   "match_pipe_alternated_rel_after_pipe_backticked_unresolved_set",
			cypher: "MATCH (a)-[rel:OTHER|`SECRETS_IAM_ASSUMES_IAM_ROLE`]->(b)\nSET rel.scope_id = unknown_var",
			want:   UnanalyzedIndexWrite{Label: "SECRETS_IAM_ASSUMES_IAM_ROLE", Reason: UnanalyzedReasonUnresolvedValue},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			refs, _ := UnanalyzedIndexWrites(tc.cypher)
			found := false
			for _, ref := range refs {
				if ref == tc.want {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("UnanalyzedIndexWrites() = %+v, want %+v", refs, tc.want)
			}
		})
	}
}

// BenchmarkGuardIndexKeyWrites measures the guard's per-statement cost on the
// hot shapes: a 500-row semantic Function batch (explicit SET fields), the same
// batch as []map[string]string rows, and a 500-row canonical entity batch
// (SET n += row.props), with nothing oversized, which is the steady state. All
// three report 0 allocs/op.
func BenchmarkGuardIndexKeyWrites(b *testing.B) {
	semanticRows := make([]map[string]any, 500)
	stringRows := make([]map[string]string, 500)
	canonicalRows := make([]map[string]any, 500)
	for i := range semanticRows {
		semanticRows[i] = functionRow(fmt.Sprintf("content-entity:e_%012d", i), fmt.Sprintf("handler%d", i), "/repo/src/service/handlers.go")
		stringRows[i] = stringFunctionRow(fmt.Sprintf("content-entity:e_%012d", i), fmt.Sprintf("handler%d", i), "/repo/src/service/handlers.go")
		canonicalRows[i] = map[string]any{
			"entity_id": fmt.Sprintf("content-entity:e_%012d", i),
			"props": map[string]any{
				"name": fmt.Sprintf("handler%d", i), "path": "/repo/src/service/handlers.go",
				"line_number": i, "repo_id": "repo-1", "lang": "go",
			},
		}
	}
	canonicalShape := "UNWIND $rows AS row\nMATCH (f:File {path: row.file_path})\nMERGE (n:Function {uid: row.entity_id})\nSET n += row.props\nMERGE (f)-[rel:CONTAINS]->(n)\nSET rel.evidence_source = 'projector/canonical',\n    rel.generation_id = row.generation_id"
	for _, bc := range []struct {
		name   string
		cypher string
		rows   any
	}{
		{"semantic_function_500", semanticFunctionShape, semanticRows},
		{"semantic_function_string_rows_500", semanticFunctionShape, stringRows},
		{"canonical_entity_props_500", canonicalShape, canonicalRows},
	} {
		b.Run(bc.name, func(b *testing.B) {
			params := map[string]any{"rows": bc.rows}
			b.ReportAllocs()
			for b.Loop() {
				if _, dropped, _ := GuardIndexKeyWrites(bc.cypher, params); dropped != nil {
					b.Fatal("unexpected drop")
				}
			}
		})
	}
}

// advisoryUpdateShape mirrors AdvisoryGroupNodeUpdateCypher (#11161): a keyed
// MATCH whose SET assigns only properties no schema key covers.
const advisoryUpdateShape = `MATCH (g:AdvisoryGroup {id: $id})
WITH g WHERE coalesce(g.cve_ids, []) <> $cve_ids
SET g.cve_ids = $cve_ids, g.advisory_ids = $advisory_ids, g.member_count = $member_count`

// TestAnalyzeIndexWritesClassifiesBoundNonKeyOnly pins the plan-level verdict
// the sweep consults: true only for a plain MATCH that names a full schema
// key and then SETs only non-key properties. Every variant that could write
// an unmeasured index key keeps the verdict false.
func TestAnalyzeIndexWritesClassifiesBoundNonKeyOnly(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cypher string
		want   bool
	}{
		{"advisory update shape", advisoryUpdateShape, true},
		{"lowercase keywords", "match (g:AdvisoryGroup {id: $id}) set g.member_count = $n", true},
		{"UNWIND-driven keyed match", "UNWIND $rows AS row\nMATCH (n:Function {uid: row.uid})\nSET n.touched = row.at", true},
		{"relationship SET beside bound node SET", "MATCH (g:AdvisoryGroup {id: $id})\nMATCH (r:Repository {id: $rid})-[e:AFFECTED_BY]->(g)\nSET g.member_count = $n, e.purl = $purl", false},
		{"key property from nested UNWIND value", "UNWIND $rows AS row\nUNWIND row.items AS item\nMATCH (n:Function {uid: row.uid})\nSET n.uid = item.id", false},
		{"key property SET from a parameter", "MATCH (g:AdvisoryGroup {id: $id}) SET g.id = $new_id", false},
		{"map merge of an unresolved alias", "UNWIND $rows AS row\nUNWIND row.items AS item\nMATCH (n:Function {uid: row.uid})\nSET n += item.props", false},
		{"map replace", "MATCH (g:AdvisoryGroup {id: $id}) SET g = {member_count: $n}", false},
		{"opaque subscript SET", "MATCH (g:AdvisoryGroup {id: $id}) SET g['member_count'] = $n", false},
		{"opaque subscript SET beside a non-key SET", "MATCH (g:AdvisoryGroup {id: $id}) SET g.member_count = $n, g['name'] = $v", false},
		{"opaque SET on a second matched node of the same label", "MATCH (g:AdvisoryGroup {id: $id})\nMATCH (h:AdvisoryGroup {id: $id2})\nSET g.member_count = $n, h['id'] = $v", false},
		{"backtick key SET on a second matched node", "MATCH (g:AdvisoryGroup {id: $id})\nMATCH (h:AdvisoryGroup {id: $id2})\nSET g.member_count = $n, h.`id` = $v", false},
		{"matched node also named by a later OPTIONAL MATCH", "MATCH (g:AdvisoryGroup {id: $id})\nOPTIONAL MATCH (g:AdvisoryGroup)-[:R]->(x)\nSET g.member_count = $n", false},
		{"label added by SET", "MATCH (g:AdvisoryGroup {id: $id}) SET g:Module, g.member_count = $n", false},
		{"mixed recognized non-key SET and unreadable indexed write", "UNWIND $rows AS row\nUNWIND row.items AS item\nMATCH (g:AdvisoryGroup {id: $id})\nSET g.member_count = $n\nMERGE (x:Parameter {name: item.name, path: row.path, function_line_number: 1})", false},
		{"match names no full schema key", "MATCH (n:Function {signature: $sig}) SET n.touched = $t", false},
		{"match names only part of a composite key", "MATCH (n:Parameter {name: $name}) SET n.touched = $t", false},
		{"property that is a key only inside a composite key", "MATCH (n:Function {uid: $uid}) SET n.line_number = $line", false},
		{"property that is a single-property key", "MATCH (n:Function {uid: $uid}) SET n.name = $name", false},
		{"optional match is not a plain match", "OPTIONAL MATCH (g:AdvisoryGroup {id: $id}) SET g.member_count = $n", false},
		{"node also created by MERGE", "MERGE (g:AdvisoryGroup {id: $id})\nWITH g\nMATCH (g:AdvisoryGroup {id: $id})\nSET g.member_count = $n", false},
		{"SET target bound to no pattern", "MATCH (g:AdvisoryGroup {id: $id}) SET h.member_count = $n", false},
		{"no SET at all", "MATCH (g:AdvisoryGroup {id: $id}) RETURN g", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan := analyzeIndexWrites(tc.cypher)
			if plan.boundNonKeyOnly != tc.want {
				t.Fatalf("boundNonKeyOnly = %v, want %v\nstatement:\n%s", plan.boundNonKeyOnly, tc.want, tc.cypher)
			}
			// The verdict says the analyzer read every write; an unanalyzed
			// entry says it did not, so the two never hold together.
			if plan.boundNonKeyOnly && len(plan.unanalyzed) > 0 {
				t.Fatalf("boundNonKeyOnly with unanalyzed %+v\nstatement:\n%s", plan.unanalyzed, tc.cypher)
			}
		})
	}
}

// TestBoundNonKeyVerdictDoesNotTouchPlanVars pins the arbiter's invariant: the
// verdict is separate from plan.vars (only indexed-property writers), so the
// guard's zero-work fast path and per-row cost do not move.
func TestBoundNonKeyVerdictDoesNotTouchPlanVars(t *testing.T) {
	t.Parallel()

	plan := analyzeIndexWrites(advisoryUpdateShape)
	if len(plan.vars) != 0 {
		t.Fatalf("plan.vars = %d entries, want 0: a non-key SET must not enter vars", len(plan.vars))
	}
	if len(plan.unanalyzed) != 0 {
		t.Fatalf("unanalyzed = %+v, want none", plan.unanalyzed)
	}
}

// TestGuardIndexKeyWritesBehaviorAroundBoundNonKeyShape proves the verdict
// changed no guard behavior: an oversized $id on the MERGE create shape still
// skips, an oversized value on a non-key SET drops and skips nothing, and a
// MATCH + SET that writes the key property with an oversized value still skips.
func TestGuardIndexKeyWritesBehaviorAroundBoundNonKeyShape(t *testing.T) {
	t.Parallel()

	big := strings.Repeat("x", 9000)
	create := "MERGE (g:AdvisoryGroup {id: $id})\nON CREATE SET g.cve_ids = $cve_ids, g.member_count = $member_count"
	if _, dropped, skip := GuardIndexKeyWrites(create, map[string]any{"id": big, "cve_ids": []string{"c"}, "member_count": 1}); !skip || len(dropped) != 1 {
		t.Fatalf("oversized $id on create: skip=%v dropped=%+v, want skip=true with one record", skip, dropped)
	}
	params := map[string]any{"id": "g1", "cve_ids": []string{big}, "advisory_ids": []string{big}, "member_count": 1}
	out, dropped, skip := GuardIndexKeyWrites(advisoryUpdateShape, params)
	if skip || len(dropped) != 0 || len(out) != len(params) {
		t.Fatalf("oversized non-key SET: skip=%v dropped=%+v, want nothing dropped or skipped", skip, dropped)
	}
	keyed := "MATCH (g:AdvisoryGroup {id: $id})\nSET g.id = $new_id"
	if _, dropped, skip := GuardIndexKeyWrites(keyed, map[string]any{"id": "g1", "new_id": big}); !skip || len(dropped) != 1 {
		t.Fatalf("oversized key SET: skip=%v dropped=%+v, want skip=true with one record", skip, dropped)
	}
}

// TestSweepClassifiesBoundNonKeySeeds is the RED/GREEN seed pair for the
// sweep's bound-non-key verdict: the advisory shape passes, and each variant
// that could write an unmeasured index key is still found.
func TestSweepClassifiesBoundNonKeySeeds(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, "internal", "storage", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package storage\n\nconst q = "+strconv.Quote(body)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("bound_nonkey.go", advisoryUpdateShape)
	write("bound_nonkey_unwind.go", "UNWIND $rows AS row\nMATCH (n:Function {uid: row.uid})\nSET n.touched = row.at")
	write("nested_key.go", "UNWIND $rows AS row\nUNWIND row.items AS item\nMATCH (n:Function {uid: row.uid})\nSET n.uid = item.id")
	write("alias_map.go", "UNWIND $rows AS row\nUNWIND row.items AS item\nMATCH (n:Function {uid: row.uid})\nSET n += item.props")
	// The sweep's own candidate detector reads only var.prop SET targets, so the
	// opaque item rides beside a readable one to make the literal a candidate.
	write("opaque_set.go", "MATCH (g:AdvisoryGroup {id: $id}) SET g.member_count = $n, g['name'] = $v")
	write("mixed.go", "UNWIND $rows AS row\nUNWIND row.items AS item\nMATCH (g:AdvisoryGroup {id: $id})\nSET g.member_count = $n\nMERGE (x:Parameter {name: item.name, path: row.path, function_line_number: 1})")
	write("opaque_other_var.go", "MATCH (g:AdvisoryGroup {id: $id}) MATCH (h:AdvisoryGroup {id: $id2}) SET g.member_count = $n, h['id'] = $v")
	write("unkeyed_match.go", "MATCH (n:Function {signature: $sig}) SET n.touched = $t")

	findings, candidates := sweepIndexedWrites(t, root, []string{"internal/storage"})
	if candidates != 8 {
		t.Fatalf("sweep examined %d seed literals, want 8", candidates)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[filepath.Base(strings.SplitN(f.file, ":", 2)[0])] = true
	}
	for _, name := range []string{"bound_nonkey.go", "bound_nonkey_unwind.go"} {
		if got[name] {
			t.Errorf("%s flagged, want clean; findings = %v", name, findings)
		}
	}
	for _, name := range []string{"nested_key.go", "alias_map.go", "opaque_set.go", "mixed.go", "opaque_other_var.go", "unkeyed_match.go"} {
		if !got[name] {
			t.Errorf("seeded violation %s not found; findings = %v", name, findings)
		}
	}
}

// TestSweepProblemKeepsUnanalyzedLoudBesideBoundVerdict pins the sweep's own
// ordering against a plan the analyzer should never build: a bound-non-key
// verdict beside an unanalyzed write. The sweep must still flag it, so a
// future analyzer slip cannot turn an unread write into a clean literal.
func TestSweepProblemKeepsUnanalyzedLoudBesideBoundVerdict(t *testing.T) {
	t.Parallel()

	plan := &indexWritePlan{
		boundNonKeyOnly: true,
		unanalyzed:      []UnanalyzedIndexWrite{{Label: "AdvisoryGroup", Reason: UnanalyzedReasonUnparsedWrite}},
	}
	if got := sweepProblem(plan); !strings.Contains(got, "guard reports") {
		t.Fatalf("sweepProblem = %q, want an unanalyzed finding", got)
	}
	if got := sweepProblem(&indexWritePlan{boundNonKeyOnly: true}); got != "" {
		t.Fatalf("sweepProblem for a clean bound verdict = %q, want empty", got)
	}
	if got := sweepProblem(&indexWritePlan{}); got == "" {
		t.Fatal("sweepProblem for a plan with no bound write and no verdict = empty, want a finding")
	}
}

// oversizedRows returns one row map carrying a 9000-byte value under field.
func oversizedRows(field string) map[string]any {
	return map[string]any{"rows": []map[string]any{{"uid": "u", field: strings.Repeat("x", 9000)}}}
}

// TestGuardIndexKeyWritesHandlesRecognizedSpellings pins the write spellings
// the analyzer reads beyond the canonical uppercase form: each writes a 9000
// byte indexed value and must drop the row.
func TestGuardIndexKeyWritesHandlesRecognizedSpellings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cypher string
		params map[string]any
	}{
		{
			name:   "lowercase keywords",
			cypher: "unwind $rows as row\nmerge (m:Module {name: row.name})",
			params: oversizedRows("name"),
		},
		{
			name:   "backtick label",
			cypher: "UNWIND $rows AS row\nMERGE (m:`Module` {name: row.name})",
			params: oversizedRows("name"),
		},
		{
			name:   "WITH row AS alias",
			cypher: "UNWIND $rows AS row\nWITH row AS r\nMERGE (m:Module {name: r.name})",
			params: oversizedRows("name"),
		},
		{
			name:   "WITH row.props AS map alias",
			cypher: "UNWIND $rows AS row\nWITH row, row.props AS p\nMERGE (n:Function {uid: row.uid})\nSET n += p",
			params: map[string]any{"rows": []map[string]any{{"uid": "u", "props": map[string]any{"name": strings.Repeat("x", 9000)}}}},
		},
		{
			name:   "label added with SET after unlabeled MERGE",
			cypher: "UNWIND $rows AS row\nMERGE (m {uid: row.uid})\nSET m:Module, m.name = row.name",
			params: oversizedRows("name"),
		},
		{
			name:   "string literal concatenated into the key",
			cypher: "UNWIND $rows AS row\nMERGE (m:Module {name: 'prefix:' + row.name})",
			params: map[string]any{"rows": []map[string]any{{"name": strings.Repeat("x", 7995)}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, dropped, skip := GuardIndexKeyWrites(tc.cypher, tc.params)
			if skip || len(dropped) != 1 {
				t.Fatalf("skip=%v dropped=%+v, want the oversized row dropped", skip, dropped)
			}
			if refs, _ := UnanalyzedIndexWrites(tc.cypher); len(refs) != 0 {
				t.Fatalf("recognized shape reported unanalyzed: %+v", refs)
			}
		})
	}
}

// TestGuardIndexKeyWritesKeepsLiteralConcatenationUnderLimit proves the
// literal bytes are counted, not just the row fields.
func TestGuardIndexKeyWritesKeepsLiteralConcatenationUnderLimit(t *testing.T) {
	t.Parallel()

	cypher := "UNWIND $rows AS row\nMERGE (m:Module {name: 'prefix:' + row.name})"
	params := map[string]any{"rows": []map[string]any{{"name": strings.Repeat("x", 7990)}}}
	if _, dropped, _ := GuardIndexKeyWrites(cypher, params); len(dropped) != 0 {
		t.Fatalf("dropped = %+v, want 7997-byte key kept", dropped)
	}
}

// TestUnanalyzedIndexWritesReportsUnhandledShapes pins the fail-loud path:
// write shapes the analyzer cannot read for a schema-indexed label are
// reported instead of passing through silently.
func TestUnanalyzedIndexWritesReportsUnhandledShapes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		cypher     string
		wantLabel  string
		wantReason string
	}{
		{
			name:       "nested UNWIND element",
			cypher:     "UNWIND $rows AS row\nUNWIND row.params AS p\nMERGE (x:Parameter {name: p.name, path: row.file_path, function_line_number: 1})",
			wantLabel:  "Parameter",
			wantReason: UnanalyzedReasonUnresolvedValue,
		},
		{
			name:       "map alias the analyzer cannot resolve",
			cypher:     "UNWIND $rows AS row\nWITH row, other.props AS p\nMERGE (n:Function {uid: row.uid})\nSET n += p",
			wantLabel:  "Function",
			wantReason: UnanalyzedReasonUnresolvedValue,
		},
		{
			name:       "backtick property key",
			cypher:     "UNWIND $rows AS row\nMERGE (m:Module {`name`: row.name})",
			wantLabel:  "Module",
			wantReason: UnanalyzedReasonUnparsedWrite,
		},
		{
			name:       "unbalanced property map",
			cypher:     "UNWIND $rows AS row\nMERGE (m:Module {name: row.name",
			wantLabel:  "Module",
			wantReason: UnanalyzedReasonUnparsedWrite,
		},
		{
			name:       "unrecognized SET item on a labeled node",
			cypher:     "UNWIND $rows AS row\nMATCH (m:Module {uid: row.uid})\nSET m['name'] = row.name",
			wantLabel:  "Module",
			wantReason: UnanalyzedReasonUnparsedWrite,
		},
		{
			name:       "node pattern the reader cannot see",
			cypher:     "UNWIND $rows AS row\nMERGE (módulo:Module {name: row.name})",
			wantLabel:  "Module",
			wantReason: UnanalyzedReasonUnboundLabel,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			refs, _ := UnanalyzedIndexWrites(tc.cypher)
			for _, ref := range refs {
				if ref.Label == tc.wantLabel && ref.Reason == tc.wantReason {
					return
				}
			}
			t.Fatalf("refs = %+v, want %s/%s", refs, tc.wantLabel, tc.wantReason)
		})
	}
}

// TestUnanalyzedIndexWritesIgnoresUnindexedAndAnalyzedWrites keeps the loud
// path quiet for statements the analyzer fully understands, including
// relationship-only MERGEs over MATCHed endpoints.
func TestUnanalyzedIndexWritesIgnoresUnindexedAndAnalyzedWrites(t *testing.T) {
	t.Parallel()

	quiet := []string{
		semanticFunctionShape,
		"UNWIND $rows AS row\nMATCH (p:Directory {path: row.parent_path})\nMATCH (d:Directory {path: row.path})\nMERGE (p)-[rel:CONTAINS]->(d)\nSET rel.evidence_source = 'projector/canonical'",
		"UNWIND $rows AS row\nMERGE (n:Function {uid: row.entity_id})\nSET n += row.props",
		"MATCH (n:Function) RETURN n.name",
		"MERGE (m:Module {name: 'fixed'})",
		// A schema label written with a property no schema index covers is
		// fully understood: there is no indexed value to measure.
		"UNWIND $rows AS row\nMATCH (n:Function {uid: row.uid})\nSET n.touched = row.at",
	}
	for _, cypher := range quiet {
		if refs, _ := UnanalyzedIndexWrites(cypher); len(refs) != 0 {
			t.Errorf("statement reported unanalyzed %+v:\n%s", refs, cypher)
		}
	}
}

// TestUnanalyzedIndexWritesFirstSightingOnce proves the WARN gate: the plan
// cache tells the caller exactly once that a statement is new.
func TestUnanalyzedIndexWritesFirstSightingOnce(t *testing.T) {
	t.Parallel()

	cypher := "UNWIND $rows AS row\nMERGE (módulo:Module {name: row.name}) // first-sighting"
	ResetUnanalyzedWarningForTest(cypher)
	t.Cleanup(func() { ResetUnanalyzedWarningForTest(cypher) })
	refs, first := UnanalyzedIndexWrites(cypher)
	if len(refs) == 0 || !first {
		t.Fatalf("first call refs=%+v first=%v, want refs and first=true", refs, first)
	}
	if refs, first = UnanalyzedIndexWrites(cypher); len(refs) == 0 || first {
		t.Fatalf("second call refs=%+v first=%v, want refs and first=false", refs, first)
	}
}

// TestGuardIndexKeyWritesUnhandledShapeStillPassesThrough documents that the
// loud path reports, and does not drop, rows the analyzer cannot reason about.
func TestGuardIndexKeyWritesUnhandledShapeStillPassesThrough(t *testing.T) {
	t.Parallel()

	cypher := "UNWIND $rows AS row\nUNWIND row.params AS p\nMERGE (x:Parameter {name: p.name, path: row.file_path, function_line_number: 1})"
	params := map[string]any{"rows": []map[string]any{{"file_path": "a", "params": []any{map[string]any{"name": strings.Repeat("x", 9000)}}}}}
	out, dropped, skip := GuardIndexKeyWrites(cypher, params)
	if skip || len(dropped) != 0 || len(out["rows"].([]map[string]any)) != 1 {
		t.Fatalf("unhandled shape must pass through: skip=%v dropped=%+v", skip, dropped)
	}
}

// BenchmarkUnanalyzedIndexWrites measures the per-statement lookup
// InstrumentedExecutor adds beside GuardIndexKeyWrites: a plan-cache hit for a
// statement with nothing to report, which is the steady state.
func BenchmarkUnanalyzedIndexWrites(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if refs, _ := UnanalyzedIndexWrites(semanticFunctionShape); refs != nil {
			b.Fatal("unexpected report")
		}
	}
}

// TestUnanalyzedIndexWritesFirstSightingUnderConcurrency proves only one of
// many concurrent callers is told a statement is new, so the WARN fires once.
func TestUnanalyzedIndexWritesFirstSightingUnderConcurrency(t *testing.T) {
	t.Parallel()

	cypher := "UNWIND $rows AS row\nMERGE (módulo:Module {name: row.name}) // concurrent-sighting"
	ResetUnanalyzedWarningForTest(cypher)
	t.Cleanup(func() { ResetUnanalyzedWarningForTest(cypher) })
	const callers = 32
	firsts := make(chan bool, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, first := UnanalyzedIndexWrites(cypher)
			firsts <- first
		}()
	}
	wg.Wait()
	close(firsts)
	n := 0
	for first := range firsts {
		if first {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d callers saw first=true, want exactly 1", n)
	}
}

func stringFunctionRow(id, name, path string) map[string]string {
	return map[string]string{
		"entity_id": id, "entity_name": name, "file_path": path,
		"repo_id": "repo-1", "semantic_kind": "function", "evidence_source": "test",
	}
}

func TestGuardIndexKeyWritesDropsOversizedStringRows(t *testing.T) {
	t.Parallel()

	rows := []map[string]string{
		stringFunctionRow("ok", "handler", "src/a.go"),
		stringFunctionRow("big-name", strings.Repeat("n", 9000), "src/b.go"),
		stringFunctionRow("big-composite", strings.Repeat("n", 4000), strings.Repeat("p", 4001)),
		stringFunctionRow("at-limit", strings.Repeat("n", 4000), strings.Repeat("p", 4000)),
	}
	out, dropped, skip := GuardIndexKeyWrites(semanticFunctionShape, map[string]any{"rows": rows})
	if skip {
		t.Fatal("skip = true, want row-level drops only")
	}
	kept, ok := out["rows"].([]map[string]string)
	if !ok {
		t.Fatalf("rows type = %T, want []map[string]string", out["rows"])
	}
	var ids []string
	for _, r := range kept {
		ids = append(ids, r["entity_id"])
	}
	if want := []string{"ok", "at-limit"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("kept rows = %v, want %v", ids, want)
	}
	if len(dropped) != 2 {
		t.Fatalf("dropped = %d records, want 2: %+v", len(dropped), dropped)
	}
	if d := dropped[0]; d.Label != "Function" || d.Property != "name" || d.KeyBytes != 9008 || d.EntityID != "big-name" || d.RepoID != "repo-1" || d.FilePath != "src/b.go" {
		t.Fatalf("dropped[0] = %+v, want Function/name 9008 bytes for big-name with triage context", d)
	}
	if len(rows) != 4 {
		t.Fatalf("caller rows mutated: len = %d, want 4", len(rows))
	}
}

func TestGuardIndexKeyWritesReturnsSameStringRowsWhenNothingOversized(t *testing.T) {
	t.Parallel()

	params := map[string]any{"rows": []map[string]string{stringFunctionRow("a", "f", "p")}}
	out, dropped, skip := GuardIndexKeyWrites(semanticFunctionShape, params)
	if skip || dropped != nil {
		t.Fatalf("skip=%v dropped=%v, want neither", skip, dropped)
	}
	if reflect.ValueOf(out).Pointer() != reflect.ValueOf(params).Pointer() {
		t.Fatal("params map copied although nothing was dropped")
	}
}

// TestIndexValuePrefixCutsOnRuneBoundary covers the exported helper the
// canonical projector shares with the statement guard: a multi-byte rune that
// straddles the byte bound must be dropped whole, never split.
func TestIndexValuePrefixCutsOnRuneBoundary(t *testing.T) {
	t.Parallel()

	short := strings.Repeat("a", 10)
	if got := IndexValuePrefix(short); got != short {
		t.Fatalf("IndexValuePrefix(short) = %q, want unchanged", got)
	}
	exact := strings.Repeat("a", IndexValuePrefixBytes)
	if got := IndexValuePrefix(exact); got != exact {
		t.Fatalf("IndexValuePrefix(exactly bound) len = %d, want unchanged %d", len(got), IndexValuePrefixBytes)
	}

	// 63 ASCII bytes then "é" (2 bytes, spans bytes 63-64) then more text: the
	// bound falls inside the rune.
	split := strings.Repeat("a", IndexValuePrefixBytes-1) + "é" + strings.Repeat("b", 50)
	got := IndexValuePrefix(split)
	if !utf8.ValidString(got) {
		t.Fatalf("prefix %q is not valid UTF-8", got)
	}
	if len(got) > IndexValuePrefixBytes {
		t.Fatalf("prefix len = %d, want <= %d", len(got), IndexValuePrefixBytes)
	}
	if want := strings.Repeat("a", IndexValuePrefixBytes-1); got != want {
		t.Fatalf("prefix = %q, want the split rune dropped: %q", got, want)
	}

	// A rune that ends exactly on the bound is kept whole.
	fit := strings.Repeat("a", IndexValuePrefixBytes-2) + "é" + strings.Repeat("b", 50)
	if got, want := IndexValuePrefix(fit), strings.Repeat("a", IndexValuePrefixBytes-2)+"é"; got != want {
		t.Fatalf("prefix = %q, want the rune ending on the bound kept: %q", got, want)
	}
}

func TestContractCanonicalIndexKeyParity(t *testing.T) {
	t.Parallel()

	if contractcanonical.MaxIndexedKeyBytes != MaxIndexKeyBytes {
		t.Fatalf("contractcanonical.MaxIndexedKeyBytes = %d, graph.MaxIndexKeyBytes = %d, want equal 8000", contractcanonical.MaxIndexedKeyBytes, MaxIndexKeyBytes)
	}
	if MaxIndexKeyBytes != 8000 {
		t.Fatalf("MaxIndexKeyBytes = %d, want 8000", MaxIndexKeyBytes)
	}
	if contractcanonical.IndexValuePrefixBytes != IndexValuePrefixBytes {
		t.Fatalf("contractcanonical.IndexValuePrefixBytes = %d, graph.IndexValuePrefixBytes = %d, want equal 64", contractcanonical.IndexValuePrefixBytes, IndexValuePrefixBytes)
	}
	if IndexValuePrefixBytes != 64 {
		t.Fatalf("IndexValuePrefixBytes = %d, want 64", IndexValuePrefixBytes)
	}

	cases := []string{
		"short",
		strings.Repeat("a", 10),
		strings.Repeat("a", IndexValuePrefixBytes),
		strings.Repeat("a", IndexValuePrefixBytes+10),
		strings.Repeat("a", 80),
		strings.Repeat("a", IndexValuePrefixBytes-1) + "é" + strings.Repeat("b", 50),
		strings.Repeat("a", IndexValuePrefixBytes-2) + "é" + strings.Repeat("b", 50),
		"é" + strings.Repeat("a", 100),
		strings.Repeat("€", 30),
	}
	for _, s := range cases {
		gotContract := contractcanonical.IndexValuePrefix(s)
		gotGraph := IndexValuePrefix(s)
		if gotContract != gotGraph {
			t.Fatalf("IndexValuePrefix mismatch for %q: contract %q vs graph %q", s, gotContract, gotGraph)
		}
		if len(gotGraph) > IndexValuePrefixBytes {
			t.Fatalf("IndexValuePrefix len = %d > %d for %q", len(gotGraph), IndexValuePrefixBytes, s)
		}
	}
}
