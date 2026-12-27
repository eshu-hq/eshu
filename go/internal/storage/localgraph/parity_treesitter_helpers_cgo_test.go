// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type paritySymbol struct {
	Path      string
	Name      string
	Kind      string
	Extractor string
	Exported  bool
	IsTest    bool
	StartLine int
	EndLine   int
	Signature string
	Receiver  string
}

type canonicalDecl struct {
	File      string `json:"file"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Receiver  string `json:"receiver,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type goldenDecl struct {
	File              string `json:"file"`
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	Receiver          string `json:"receiver,omitempty"`
	Exported          bool   `json:"exported"`
	IsTest            bool   `json:"is_test"`
	StartLine         int    `json:"start_line"`
	EndLine           int    `json:"end_line"`
	DecoratorContains string `json:"decorator_contains,omitempty"`
}

type languageParityGolden struct {
	Language           string          `json:"language"`
	ParityProven       bool            `json:"parity_proven"`
	MismatchReason     string          `json:"mismatch_reason,omitempty"`
	Fixtures           []string        `json:"fixtures"`
	Forbidden          []string        `json:"forbidden_names"`
	Declarations       []goldenDecl    `json:"declarations"`
	ParserDeclarations []canonicalDecl `json:"parser_declarations"`
}

func loadLanguageGolden(t *testing.T, lang string) languageParityGolden {
	t.Helper()
	p := filepath.Join("testdata", "parity", lang+".golden.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read golden %q: %v", p, err)
	}
	var g languageParityGolden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("unmarshal golden %q: %v", p, err)
	}
	if g.Language != lang {
		t.Fatalf("golden %q language = %q, want %q", p, g.Language, lang)
	}
	if len(g.Fixtures) == 0 {
		t.Fatalf("golden %q has no fixtures", p)
	}
	return g
}

func sortCanonicalDecls(decls []canonicalDecl) {
	sort.Slice(decls, func(i, j int) bool {
		if decls[i].File != decls[j].File {
			return decls[i].File < decls[j].File
		}
		if decls[i].StartLine != decls[j].StartLine {
			return decls[i].StartLine < decls[j].StartLine
		}
		if decls[i].Kind != decls[j].Kind {
			return decls[i].Kind < decls[j].Kind
		}
		if decls[i].Receiver != decls[j].Receiver {
			return decls[i].Receiver < decls[j].Receiver
		}
		return decls[i].Name < decls[j].Name
	})
}

func diffCanonicalDecls(localDecls, parserDecls []canonicalDecl) []string {
	localSet := make(map[canonicalDecl]int, len(localDecls))
	for _, d := range localDecls {
		localSet[d]++
	}
	parserSet := make(map[canonicalDecl]int, len(parserDecls))
	for _, d := range parserDecls {
		parserSet[d]++
	}
	var diffs []string
	for k, pCount := range parserSet {
		if lCount := localSet[k]; lCount < pCount {
			diffs = append(diffs, fmt.Sprintf("MISSING_IN_LOCAL (local=%d parser=%d): %+v", lCount, pCount, k))
		}
	}
	for k, lCount := range localSet {
		if pCount := parserSet[k]; lCount > pCount {
			diffs = append(diffs, fmt.Sprintf("EXTRA_IN_LOCAL (local=%d parser=%d): %+v", lCount, pCount, k))
		}
	}
	sort.Strings(diffs)
	return diffs
}

func formatCanonicalList(decls []canonicalDecl) string {
	b, _ := json.MarshalIndent(decls, "", "  ")
	return string(b)
}

func assertMatchesGolden(t *testing.T, lang string, syms []paritySymbol, want []goldenDecl) {
	t.Helper()
	got := make([]goldenDecl, 0, len(syms))
	sigByKey := make(map[string]string, len(syms))
	for _, s := range syms {
		file := filepath.Base(s.Path)
		got = append(got, goldenDecl{
			File:      file,
			Name:      s.Name,
			Kind:      s.Kind,
			Receiver:  s.Receiver,
			Exported:  s.Exported,
			IsTest:    s.IsTest,
			StartLine: s.StartLine,
			EndLine:   s.EndLine,
		})
		key := fmt.Sprintf("%s|%s|%s|%s|%d", file, s.Kind, s.Receiver, s.Name, s.StartLine)
		sigByKey[key] = s.Signature
	}
	sort.Slice(got, func(i, j int) bool {
		if got[i].File != got[j].File {
			return got[i].File < got[j].File
		}
		if got[i].StartLine != got[j].StartLine {
			return got[i].StartLine < got[j].StartLine
		}
		if got[i].Kind != got[j].Kind {
			return got[i].Kind < got[j].Kind
		}
		return got[i].Name < got[j].Name
	})

	if len(got) != len(want) {
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		t.Errorf("%s golden count mismatch: got %d symbols, want %d\ngot=%s", lang, len(got), len(want), string(gotJSON))
		return
	}
	for i := range want {
		w := want[i]
		g := got[i]
		if g.File != w.File || g.Name != w.Name || g.Kind != w.Kind || g.Receiver != w.Receiver ||
			g.Exported != w.Exported || g.IsTest != w.IsTest || g.StartLine != w.StartLine || g.EndLine != w.EndLine {
			t.Errorf("%s golden[%d] mismatch:\n  got:  %+v\n  want: %+v", lang, i, g, w)
		}
		if w.DecoratorContains != "" {
			key := fmt.Sprintf("%s|%s|%s|%s|%d", g.File, g.Kind, g.Receiver, g.Name, g.StartLine)
			if !strings.Contains(sigByKey[key], w.DecoratorContains) {
				t.Errorf("%s symbol %s signature %q missing decorator/attribute %q", lang, g.Name, sigByKey[key], w.DecoratorContains)
			}
		}
	}
}
