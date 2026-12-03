// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package searchhybrid

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/searchdocs"
)

// MaxBodyTerms bounds the number of distinct non-protected body terms kept from
// ContextText for one document. Identity and symbol terms from Title, Path, and
// Labels are never truncated so exact symbol lookups retain 100% recall while
// preventing monorepo term-posting bloat (#11944).
const MaxBodyTerms = 128

// lexicalStopwords is the single symmetric stopword vocabulary shared by
// DocumentTerms, QueryTerms, in-memory BM25 indexing, and persisted Postgres
// BM25 reads/writes.
//
// Domain, security, cloud, and architecture identifiers (such as auth, token,
// id, sql, aws, gcp, s3, k8s, pod, cve, api, config, shared, iam, tls, jwt,
// rds, eks, vpc, error, context, state, key, node, root) are deliberately
// excluded from this set.
var lexicalStopwords = map[string]struct{}{
	// English prose stopwords (2-letter).
	"an": {}, "as": {}, "at": {}, "be": {}, "by": {}, "do": {}, "he": {},
	"if": {}, "in": {}, "is": {}, "it": {}, "me": {}, "my": {}, "no": {},
	"of": {}, "on": {}, "or": {}, "so": {}, "to": {}, "up": {}, "us": {},
	"we": {},

	// English prose stopwords (3+ letters).
	"about": {}, "above": {}, "after": {}, "again": {}, "against": {},
	"all": {}, "also": {}, "am": {}, "and": {}, "any": {}, "are": {},
	"aren": {}, "because": {}, "been": {}, "before": {}, "being": {},
	"below": {}, "between": {}, "both": {}, "but": {}, "can": {},
	"cannot": {}, "could": {}, "did": {}, "didn": {}, "does": {},
	"doesn": {}, "doing": {}, "don": {}, "done": {}, "down": {},
	"during": {}, "each": {}, "etc": {}, "few": {}, "for": {}, "from": {},
	"further": {}, "had": {}, "hadn": {}, "has": {}, "hasn": {}, "have": {},
	"haven": {}, "having": {}, "her": {}, "here": {}, "hers": {},
	"herself": {}, "him": {}, "himself": {}, "his": {}, "how": {},
	"into": {}, "isn": {}, "its": {}, "itself": {}, "just": {}, "may": {},
	"might": {}, "more": {}, "most": {}, "must": {}, "nor": {}, "not": {},
	"now": {}, "off": {}, "once": {}, "only": {}, "onto": {}, "other": {},
	"our": {}, "ours": {}, "ourselves": {}, "out": {}, "over": {},
	"own": {}, "per": {}, "same": {}, "she": {}, "should": {},
	"shouldn": {}, "some": {}, "such": {}, "than": {}, "that": {},
	"the": {}, "their": {}, "theirs": {}, "them": {}, "themselves": {},
	"then": {}, "there": {}, "these": {}, "they": {}, "this": {},
	"those": {}, "through": {}, "too": {}, "under": {}, "until": {},
	"use": {}, "used": {}, "using": {}, "very": {}, "via": {}, "was": {},
	"wasn": {}, "were": {}, "weren": {}, "what": {}, "when": {},
	"where": {}, "which": {}, "while": {}, "who": {}, "whom": {},
	"whose": {}, "why": {}, "will": {}, "with": {}, "won": {}, "would": {},
	"wouldn": {}, "yet": {}, "you": {}, "your": {}, "yours": {},
	"yourself": {}, "yourselves": {},

	// Programming language declarations and modifiers (Go, TS/JS, Python, Java, Rust, C/C++, HCL).
	"abstract": {}, "async": {}, "await": {}, "class": {}, "const": {},
	"crate": {}, "declare": {}, "def": {}, "default": {}, "enum": {},
	"export": {}, "extends": {}, "extern": {}, "final": {}, "fn": {},
	"func": {}, "function": {}, "global": {}, "impl": {}, "implements": {},
	"import": {}, "inline": {}, "interface": {}, "let": {}, "local": {},
	"locals": {}, "module": {}, "mut": {}, "namespace": {}, "nonlocal": {},
	"override": {}, "package": {}, "private": {}, "protected": {},
	"pub": {}, "public": {}, "readonly": {}, "require": {}, "static": {},
	"struct": {}, "template": {}, "trait": {}, "type": {}, "typedef": {},
	"typename": {}, "var": {}, "virtual": {}, "void": {},

	// Control flow and expression keywords.
	"assert": {}, "break": {}, "case": {}, "catch": {}, "continue": {},
	"debugger": {}, "defer": {}, "delete": {}, "elif": {}, "else": {},
	"endif": {}, "except": {}, "fallthrough": {}, "finally": {}, "goto": {},
	"instanceof": {}, "keyof": {}, "lambda": {}, "match": {}, "new": {},
	"pass": {}, "raise": {}, "range": {}, "return": {}, "select": {},
	"sizeof": {}, "super": {}, "switch": {}, "throw": {},
	"throws": {}, "try": {}, "typeof": {}, "yield": {},

	// Primitive literals and built-in scalar/collection types.
	"array": {}, "bool": {}, "boolean": {}, "byte": {}, "chan": {},
	"cls": {}, "dict": {}, "false": {}, "float": {}, "float32": {},
	"float64": {}, "int": {}, "int16": {}, "int32": {}, "int64": {},
	"int8": {}, "iota": {}, "list": {}, "never": {}, "nil": {}, "none": {},
	"null": {}, "number": {}, "object": {}, "rune": {}, "self": {},
	"str": {}, "string": {}, "true": {}, "tuple": {}, "uint": {},
	"uint16": {}, "uint32": {}, "uint64": {}, "uint8": {}, "uintptr": {},
	"undefined": {}, "unknown": {},

	// Ubiquitous runtime shorthands.
	"append": {}, "cap": {}, "ctx": {}, "err": {}, "fmt": {}, "len": {},
	"make": {}, "ok": {}, "print": {}, "printf": {}, "println": {},
	"sprintf": {}, "std": {}, "vec": {},

	// File extensions and monorepo projection boilerplate.
	"apps": {}, "artifact": {}, "cjs": {}, "cpp": {}, "css": {},
	"dist": {}, "entities": {}, "entity": {}, "file": {}, "files": {},
	"go": {}, "hcl": {}, "hpp": {}, "html": {}, "java": {}, "js": {},
	"json": {}, "jsx": {}, "kt": {}, "language": {}, "languages": {},
	"lib": {}, "libs": {}, "md": {}, "mjs": {}, "packages": {}, "pkg": {},
	"py": {}, "rb": {}, "rs": {}, "scss": {}, "sh": {}, "src": {},
	"tf": {}, "tfvars": {}, "toml": {}, "ts": {}, "tsx": {}, "txt": {},
	"variable": {}, "variables": {}, "xml": {}, "yaml": {}, "yml": {},

	// Generic low-signal code scaffolding and markup tokens.
	"arg": {}, "args": {}, "arr": {}, "buf": {}, "cb": {}, "cfg": {},
	"classname": {}, "cnt": {}, "common": {}, "div": {}, "elem": {},
	"helper": {}, "helpers": {}, "idx": {}, "index": {}, "item": {},
	"items": {}, "num": {}, "obj": {}, "option": {}, "options": {},
	"opts": {}, "param": {}, "params": {}, "pos": {}, "prop": {},
	"props": {}, "req": {}, "res": {}, "resp": {}, "result": {},
	"results": {}, "span": {}, "temp": {}, "tmp": {}, "types": {},
	"util": {}, "utils": {}, "val": {}, "value": {}, "values": {},
	"viewbox": {}, "xmlns": {},
}

func isStopword(token string) bool {
	if token == "" {
		return true
	}
	if len(token) == 1 && token[0] < utf8.RuneSelf {
		return true
	}
	_, blocked := lexicalStopwords[token]
	return blocked
}

func canonicalUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	// encoding/json persists each invalid input byte as one Unicode
	// replacement character. Canonicalize the searchable text the same way so
	// its hash and tokens remain stable after a document is written and read back.
	return string([]rune(text))
}

func tokenize(text string) []string {
	raw := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	if len(raw) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(raw))
	for _, token := range raw {
		if isStopword(token) {
			continue
		}
		filtered = append(filtered, token)
	}
	return filtered
}

func tokenCounts(text string) map[string]int {
	counts := make(map[string]int)
	for _, token := range tokenize(text) {
		counts[token]++
	}
	return counts
}

func isAllASCIIDigits(token string) bool {
	if token == "" {
		return false
	}
	for i := 0; i < len(token); i++ {
		if token[i] < '0' || token[i] > '9' {
			return false
		}
	}
	return true
}

type termFreqEntry struct {
	term string
	freq int
}

// DocumentTerms returns the BM25 token frequencies for doc using the symmetric
// stopword filter and two-tier retention policy:
//   - Protected identity/symbol tier (Title, Path, Labels): stopword-filtered
//     only, never truncated.
//   - Capped body tier (ContextText): stopword-filtered and bounded to at most
//     MaxBodyTerms distinct body-only terms selected deterministically by
//     frequency DESC, non-numeric before pure-digit, lexicographic term ASC.
func DocumentTerms(doc searchdocs.Document) map[string]int {
	identityParts := make([]string, 0, 2+len(doc.Labels))
	identityParts = append(identityParts, doc.Title, doc.Path)
	identityParts = append(identityParts, doc.Labels...)
	terms := tokenCounts(canonicalUTF8(strings.Join(identityParts, " ")))

	bodyCounts := tokenCounts(canonicalUTF8(doc.ContextText))
	if len(bodyCounts) == 0 {
		return terms
	}

	// Merge body frequencies for protected identity terms first so they keep
	// their full term frequency without consuming a capped body-only slot.
	for term, freq := range bodyCounts {
		if _, protected := terms[term]; protected {
			terms[term] += freq
			delete(bodyCounts, term)
		}
	}

	if len(bodyCounts) <= MaxBodyTerms {
		for term, freq := range bodyCounts {
			terms[term] += freq
		}
		return terms
	}

	ranked := make([]termFreqEntry, 0, len(bodyCounts))
	for term, freq := range bodyCounts {
		ranked = append(ranked, termFreqEntry{term: term, freq: freq})
	}
	sort.Slice(ranked, func(i int, j int) bool {
		if ranked[i].freq != ranked[j].freq {
			return ranked[i].freq > ranked[j].freq
		}
		iNum := isAllASCIIDigits(ranked[i].term)
		jNum := isAllASCIIDigits(ranked[j].term)
		if iNum != jNum {
			return !iNum
		}
		return ranked[i].term < ranked[j].term
	})
	for _, entry := range ranked[:MaxBodyTerms] {
		terms[entry.term] += entry.freq
	}
	return terms
}

// QueryTerms returns BM25 token frequencies for query using the same symmetric
// stopword-filtered tokenizer as DocumentTerms and the in-memory hybrid index.
func QueryTerms(query string) map[string]int {
	return tokenCounts(canonicalUTF8(query))
}
