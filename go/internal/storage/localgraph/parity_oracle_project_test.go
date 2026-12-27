// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"fmt"
	"sort"
	"strings"
)

type projectedDecl struct {
	File      string `json:"file"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Receiver  string `json:"receiver,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

var knownDeclarationBuckets = map[string]struct{}{
	"classes":      {},
	"structs":      {},
	"records":      {},
	"interfaces":   {},
	"traits":       {},
	"protocols":    {},
	"enums":        {},
	"unions":       {},
	"typedefs":     {},
	"type_aliases": {},
	"modules":      {},
	"functions":    {},
}

var ignoredNonDeclarationBuckets = map[string]struct{}{
	"annotations":             {},
	"components":              {},
	"embedded_shell_commands": {},
	"function_calls":          {},
	"impl_blocks":             {},
	"imports":                 {},
	"js_parse_bounded":        {},
	"macros":                  {},
	"module_inclusions":       {},
	"orm_table_mappings":      {},
	"php_parse_bounded":       {},
	"properties":              {},
	"type_annotations":        {},
	"variables":               {},
}

// extractDeclarationBuckets extracts declaration buckets from a raw eshu-parser
// payload and fails closed if the parser emits any unknown []map[string]any
// bucket key not explicitly classified as declaration or non-declaration.
func extractDeclarationBuckets(payload map[string]any) (map[string][]map[string]any, error) {
	keys := make([]string, 0, len(payload))
	for k := range payload {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	buckets := make(map[string][]map[string]any, len(knownDeclarationBuckets))
	for _, k := range keys {
		rows, isBucket := payload[k].([]map[string]any)
		if !isBucket {
			continue
		}
		if _, ok := knownDeclarationBuckets[k]; ok {
			if len(rows) > 0 {
				buckets[k] = rows
			}
			continue
		}
		if _, ok := ignoredNonDeclarationBuckets[k]; ok {
			continue
		}
		return nil, fmt.Errorf("unknown eshu-parser payload bucket %q: classify in knownDeclarationBuckets or ignoredNonDeclarationBuckets", k)
	}
	return buckets, nil
}

// projectRawOracleBuckets projects canonical eshu-parser raw declaration buckets
// into localgraph's canonical declaration shape. It fails closed on any bucket
// key outside knownDeclarationBuckets. This function is the single source of
// truth shared between parity_oracle_provenance_test.go and
// scripts/resnapshot-localgraph-parity-oracle.sh.
func projectRawOracleBuckets(file string, buckets map[string][]map[string]any) ([]projectedDecl, error) {
	for k := range buckets {
		if _, ok := knownDeclarationBuckets[k]; !ok {
			return nil, fmt.Errorf("unknown raw oracle declaration bucket %q in %s", k, file)
		}
	}
	var out []projectedDecl
	appendRow := func(name, kind, receiver string, start, end int) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if end < start {
			end = start
		}
		out = append(out, projectedDecl{
			File:      file,
			Name:      name,
			Kind:      kind,
			Receiver:  strings.TrimSpace(receiver),
			StartLine: start,
			EndLine:   end,
		})
	}
	strField := func(m map[string]any, key string) string {
		s, _ := m[key].(string)
		return strings.TrimSpace(s)
	}
	intField := func(m map[string]any, key string) int {
		switch v := m[key].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case int64:
			return int(v)
		default:
			return 0
		}
	}
	for _, r := range buckets["classes"] {
		switch strField(r, "declaration_kind") {
		case "struct":
			appendRow(strField(r, "name"), "struct", "", intField(r, "line_number"), intField(r, "end_line"))
		case "enum", "object", "union":
			appendRow(strField(r, "name"), "type", "", intField(r, "line_number"), intField(r, "end_line"))
		case "companion_object":
			continue
		default:
			appendRow(strField(r, "name"), "class", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, r := range buckets["structs"] {
		appendRow(strField(r, "name"), "struct", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, r := range buckets["records"] {
		appendRow(strField(r, "name"), "class", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, b := range []string{"interfaces", "traits", "protocols"} {
		for _, r := range buckets[b] {
			appendRow(strField(r, "name"), "interface", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, b := range []string{"enums", "unions", "typedefs", "type_aliases"} {
		for _, r := range buckets[b] {
			appendRow(strField(r, "name"), "type", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, r := range buckets["modules"] {
		appendRow(strField(r, "name"), "module", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, r := range buckets["functions"] {
		receiver := strField(r, "class_context")
		if receiver == "" {
			receiver = strField(r, "context")
		}
		if receiver == "" {
			receiver = strField(r, "impl_context")
		}
		if receiver == "" {
			receiver = strField(r, "trait_context")
		}
		kind := "function"
		if receiver != "" {
			kind = "method"
		}
		appendRow(strField(r, "name"), kind, receiver, intField(r, "line_number"), intField(r, "end_line"))
	}
	return out, nil
}

func sortProjectedDecls(decls []projectedDecl) {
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
