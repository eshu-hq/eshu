// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import "strings"

// ResourceAddressKey returns a deterministic matching key for a canonical
// Terraform resource address: "TYPE.NAME" (or, for a state-side data source,
// "data.TYPE.NAME"), with any leading "module.<name>[<index>]." chain AND any
// trailing per-instance "[INDEX]" suffix stripped.
//
// Two independent normalizations happen:
//  1. Leading module prefixes are front-stripped left-to-right so quoted keys
//     inside module call indices (e.g. module.vpc["a.b"].aws_x.y) do not break
//     dot splitting.
//  2. A trailing per-instance "[INDEX]" bracket group (such as "[index:0]",
//     "[key:abc]", `["key"]`, or "[0]") is stripped via
//     StripTrailingIndexSuffix.
//
// The "data." prefix is preserved intact when present so a state-side data
// source does not collide with an unrelated managed resource of the same
// TYPE.NAME.
//
// Returns ("", false) when the address does not resolve to a well-formed
// TYPE.NAME shape after stripping module prefixes and the trailing index —
// a malformed address, a module-only chain with no trailing resource, or an
// unterminated bracket/quote anywhere in the address. Callers MUST fail closed
// on false rather than guessing.
func ResourceAddressKey(address string) (string, bool) {
	remaining := address
	for {
		rest, ok := strings.CutPrefix(remaining, "module.")
		if !ok {
			break
		}
		afterName, ok := skipModuleNameSegment(rest)
		if !ok {
			return "", false
		}
		remaining = afterName
	}
	if !hasResourceTypeNameShape(remaining) {
		return "", false
	}
	stripped, ok := StripTrailingIndexSuffix(remaining)
	if !ok {
		return "", false
	}
	return stripped, true
}

// ParseModuleChainAndResource splits a Terraform resource address into its
// unindexed module call chain (outermost to innermost) and its normalized
// trailing resource address (e.g. "aws_rds_cluster_instance.this" or
// "data.aws_ami.ubuntu"). Returns ok=false for malformed addresses.
func ParseModuleChainAndResource(address string) (moduleNames []string, resourceAddr string, ok bool) {
	remaining := strings.TrimSpace(address)
	if remaining == "" {
		return nil, "", false
	}
	for {
		rest, hasPrefix := strings.CutPrefix(remaining, "module.")
		if !hasPrefix {
			break
		}
		seg, after, splitOK := splitModuleNameSegment(rest)
		if !splitOK {
			return nil, "", false
		}
		unindexed, stripOK := StripTrailingIndexSuffix(seg)
		if !stripOK || unindexed == "" || strings.ContainsAny(unindexed, `[]".`) {
			return nil, "", false
		}
		moduleNames = append(moduleNames, unindexed)
		remaining = after
	}
	resourceAddr, ok = ResourceAddressKey(remaining)
	if !ok || resourceAddr == "" {
		return nil, "", false
	}
	return moduleNames, resourceAddr, true
}

// StripTrailingIndexSuffix removes a well-formed trailing "[INDEX]" bracket
// group from address — e.g. "[index:<N>]", "[key:<hash>]", `["key"]`, or
// "[0]" — while tracking bracket depth and double-quote state so a literal "["
// inside a quoted index key is not mistaken for a bracket boundary.
//
// Returns (address, true) unchanged when address carries no trailing index at
// all or when a bracket group does not run cleanly to the end of the string.
// Returns ("", false) when brackets or quotes are unterminated or unbalanced.
func StripTrailingIndexSuffix(address string) (string, bool) {
	depth := 0
	inQuotes := false
	openIdx := -1
	closeIdx := -1
	for i := 0; i < len(address); i++ {
		switch c := address[i]; {
		case c == '"':
			inQuotes = !inQuotes
		case inQuotes:
			// Inside a quoted index key: "[" and "]" are literal key content.
		case c == '[':
			if depth == 0 {
				openIdx = i
				closeIdx = -1
			}
			depth++
		case c == ']':
			depth--
			if depth < 0 {
				return "", false
			}
			if depth == 0 {
				closeIdx = i
			}
		}
	}
	if inQuotes || depth != 0 {
		return "", false
	}
	if openIdx == -1 || closeIdx != len(address)-1 {
		return address, true
	}
	return address[:openIdx], true
}

func skipModuleNameSegment(rest string) (string, bool) {
	_, after, ok := splitModuleNameSegment(rest)
	return after, ok
}

func splitModuleNameSegment(rest string) (segment string, after string, ok bool) {
	depth := 0
	inQuotes := false
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c == '"':
			inQuotes = !inQuotes
		case inQuotes:
		case c == '[':
			if depth == 0 && i == 0 {
				return "", "", false
			}
			depth++
		case c == ']':
			depth--
			if depth < 0 {
				return "", "", false
			}
		case c == '.' && depth == 0:
			if i == 0 {
				return "", "", false
			}
			return rest[:i], rest[i+1:], true
		}
	}
	return "", "", false
}

func hasResourceTypeNameShape(remaining string) bool {
	if rest, isData := strings.CutPrefix(remaining, "data."); isData {
		return hasTwoSegmentDot(rest)
	}
	return hasTwoSegmentDot(remaining)
}

func hasTwoSegmentDot(s string) bool {
	depth := 0
	inQuotes := false
	dotIdx := -1
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			inQuotes = !inQuotes
		case inQuotes:
		case c == '[':
			if depth == 0 && (i == 0 || i == dotIdx+1) {
				return false
			}
			depth++
		case c == ']':
			depth--
			if depth < 0 {
				return false
			}
		case c == '.' && depth == 0:
			if dotIdx != -1 || i == 0 || i == len(s)-1 {
				return false
			}
			dotIdx = i
		}
	}
	return dotIdx > 0 && dotIdx < len(s)-1 && !inQuotes && depth == 0
}
