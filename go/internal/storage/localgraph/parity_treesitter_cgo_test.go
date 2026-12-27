// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

var allTwelveTreeSitterLanguages = []string{
	"c",
	"cpp",
	"csharp",
	"java",
	"javascript",
	"kotlin",
	"php",
	"python",
	"ruby",
	"rust",
	"swift",
	"typescript",
}

func TestParityAllowlistDefensiveCopyAndLookup(t *testing.T) {
	proven := localgraph.ParityProvenTreeSitterLanguages()
	if !slices.IsSorted(proven) {
		t.Fatalf("ParityProvenTreeSitterLanguages() is not sorted: %v", proven)
	}
	if len(proven) == 0 {
		t.Fatal("ParityProvenTreeSitterLanguages() is empty; expected proven languages")
	}

	origFirst := proven[0]
	proven[0] = "mutated_invalid"
	again := localgraph.ParityProvenTreeSitterLanguages()
	if again[0] != origFirst {
		t.Fatalf("ParityProvenTreeSitterLanguages() returned aliased backing array: got %q want %q", again[0], origFirst)
	}

	for _, lang := range again {
		if !localgraph.IsTreeSitterParityProven(lang) {
			t.Errorf("IsTreeSitterParityProven(%q) = false, want true", lang)
		}
		if !localgraph.IsTreeSitterParityProven(" " + strings.ToUpper(lang) + " ") {
			t.Errorf("IsTreeSitterParityProven(%q uppercase/padded) = false, want true", lang)
		}
	}
	if localgraph.IsTreeSitterParityProven("") || localgraph.IsTreeSitterParityProven("nonexistent_lang") {
		t.Error("IsTreeSitterParityProven returned true for invalid language")
	}
}

func TestTreeSitterDifferentialParityAllTwelveLanguages(t *testing.T) {
	ctx := context.Background()

	var provenFromLive []string
	var unprovenFromLive []string

	for _, lang := range allTwelveTreeSitterLanguages {
		t.Run(lang, func(t *testing.T) {
			golden := loadLanguageGolden(t, lang)
			localDecls, localSyms := runLocalExtractionForLanguage(t, ctx, lang, golden.Fixtures)
			parserDecls := append([]canonicalDecl(nil), golden.ParserDeclarations...)
			sortCanonicalDecls(parserDecls)
			if len(parserDecls) == 0 {
				t.Fatalf("%s golden missing canonical parser_declarations oracle", lang)
			}

			for _, sym := range localSyms {
				if sym.Extractor != localgraph.ExtractorTreeSitter {
					t.Errorf("%s symbol %q extractor = %q, want %q", lang, sym.Name, sym.Extractor, localgraph.ExtractorTreeSitter)
				}
				for _, banned := range golden.Forbidden {
					if sym.Name == banned {
						t.Errorf("%s extracted forbidden negative-case symbol %q at %s:%d", lang, sym.Name, sym.Path, sym.StartLine)
					}
				}
			}

			assertMatchesGolden(t, lang, localSyms, golden.Declarations)

			diffs := diffCanonicalDecls(localDecls, parserDecls)
			if golden.ParityProven {
				if len(diffs) > 0 {
					t.Errorf("%s marked parity_proven=true but has differential mismatches vs canonical eshu-parser oracle:\n%s\nlocal=%s\nparser=%s",
						lang, strings.Join(diffs, "\n"), formatCanonicalList(localDecls), formatCanonicalList(parserDecls))
				}
				if !localgraph.IsTreeSitterParityProven(lang) {
					t.Errorf("%s passed parity but IsTreeSitterParityProven(%q) = false", lang, lang)
				}
				provenFromLive = append(provenFromLive, lang)
			} else {
				if localgraph.IsTreeSitterParityProven(lang) {
					t.Errorf("%s is marked parity_proven=false in golden but appears in ParityProvenTreeSitterLanguages()", lang)
				}
				if golden.MismatchReason == "" {
					t.Errorf("%s is marked parity_proven=false without a documented mismatch_reason", lang)
				}
				if len(diffs) == 0 {
					t.Errorf("%s achieved 100%% parity vs canonical eshu-parser oracle; promote it to parity_proven=true and allowlist", lang)
				}
				unprovenFromLive = append(unprovenFromLive, lang)
			}
		})
	}

	sort.Strings(provenFromLive)
	gotAllowlist := localgraph.ParityProvenTreeSitterLanguages()
	if !slices.Equal(gotAllowlist, provenFromLive) {
		t.Fatalf("ParityProvenTreeSitterLanguages() = %v, want exact live-proven set %v (unproven: %v)",
			gotAllowlist, provenFromLive, unprovenFromLive)
	}
}

func TestDiffCanonicalDeclsChecksExactMultisetCountsAndKinds(t *testing.T) {
	decl := canonicalDecl{File: "a.ts", Name: "run", Kind: "method", Receiver: "Runner", StartLine: 10, EndLine: 14}
	if diffs := diffCanonicalDecls([]canonicalDecl{decl, decl}, []canonicalDecl{decl}); len(diffs) == 0 {
		t.Fatal("diffCanonicalDecls ignored duplicate count mismatch (local=2, parser=1), want non-empty diff")
	}
	if diffs := diffCanonicalDecls([]canonicalDecl{decl}, []canonicalDecl{decl, decl}); len(diffs) == 0 {
		t.Fatal("diffCanonicalDecls ignored duplicate count mismatch (local=1, parser=2), want non-empty diff")
	}
	if diffs := diffCanonicalDecls([]canonicalDecl{decl, decl}, []canonicalDecl{decl, decl}); len(diffs) != 0 {
		t.Fatalf("diffCanonicalDecls reported diff for matching counts: %v", diffs)
	}
	// Kind differences must NEVER be collapsed (e.g. struct vs class or type vs class).
	rsLocal := canonicalDecl{File: "sample.rs", Name: "Engine", Kind: "struct", StartLine: 21, EndLine: 23}
	rsParser := canonicalDecl{File: "sample.rs", Name: "Engine", Kind: "class", StartLine: 21, EndLine: 23}
	if diffs := diffCanonicalDecls([]canonicalDecl{rsLocal}, []canonicalDecl{rsParser}); len(diffs) == 0 {
		t.Fatal("diffCanonicalDecls collapsed struct vs class kind mismatch, want non-empty diff")
	}
	ktLocal := canonicalDecl{File: "Sample.kt", Name: "Mode", Kind: "type", StartLine: 20, EndLine: 23}
	ktParser := canonicalDecl{File: "Sample.kt", Name: "Mode", Kind: "class", StartLine: 20, EndLine: 23}
	if diffs := diffCanonicalDecls([]canonicalDecl{ktLocal}, []canonicalDecl{ktParser}); len(diffs) == 0 {
		t.Fatal("diffCanonicalDecls collapsed type vs class kind mismatch, want non-empty diff")
	}
}

func runLocalExtractionForLanguage(
	t *testing.T,
	ctx context.Context,
	lang string,
	fixtures []string,
) ([]canonicalDecl, []paritySymbol) {
	t.Helper()
	repoDir := t.TempDir()
	srcDir := filepath.Join(repoDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}

	for _, fix := range fixtures {
		body, err := os.ReadFile(filepath.Join("testdata", "parity", "fixtures", fix))
		if err != nil {
			t.Fatalf("read fixture %q: %v", fix, err)
		}
		dst := filepath.Join(srcDir, fix)
		if err := os.WriteFile(dst, body, 0o600); err != nil {
			t.Fatalf("write fixture %q: %v", dst, err)
		}
	}

	dbPath := filepath.Join(t.TempDir(), lang+".sqlite")
	store, err := localgraph.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("localgraph.Open(%s): %v", lang, err)
	}
	defer func() { _ = store.Close() }()

	stats, err := store.IndexWorktree(ctx, localgraph.IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("IndexWorktree(%s): %v", lang, err)
	}
	if stats.FilesIndexed != len(fixtures) {
		t.Fatalf("IndexWorktree(%s) indexed %d files, want %d", lang, stats.FilesIndexed, len(fixtures))
	}

	syms := readParitySymbolsFromSQLite(t, ctx, dbPath, lang)

	localDecls := make([]canonicalDecl, 0, len(syms))
	for _, s := range syms {
		localDecls = append(localDecls, canonicalDecl{
			File:      filepath.Base(s.Path),
			Name:      s.Name,
			Kind:      s.Kind,
			Receiver:  s.Receiver,
			StartLine: s.StartLine,
			EndLine:   s.EndLine,
		})
	}
	sortCanonicalDecls(localDecls)

	return localDecls, syms
}

func readParitySymbolsFromSQLite(t *testing.T, ctx context.Context, dbPath, lang string) []paritySymbol {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		t.Fatalf("sql.Open(%s): %v", dbPath, err)
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(
		ctx,
		`SELECT path, name, kind, extractor, exported, is_test, start_line, end_line, signature, receiver
		 FROM nodes
		 WHERE LOWER(language) = LOWER(?)
		 ORDER BY path ASC, start_line ASC, kind ASC, name ASC`,
		lang,
	)
	if err != nil {
		t.Fatalf("query nodes(%s): %v", lang, err)
	}
	defer func() { _ = rows.Close() }()

	var out []paritySymbol
	for rows.Next() {
		var s paritySymbol
		var exported, isTest int
		if err := rows.Scan(
			&s.Path, &s.Name, &s.Kind, &s.Extractor,
			&exported, &isTest, &s.StartLine, &s.EndLine, &s.Signature, &s.Receiver,
		); err != nil {
			t.Fatalf("scan node(%s): %v", lang, err)
		}
		s.Exported = exported != 0
		s.IsTest = isTest != 0
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err(%s): %v", lang, err)
	}
	return out
}
