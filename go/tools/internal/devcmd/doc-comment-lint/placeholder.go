// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "strings"

// fillerTokens are the words a doc comment may hold, besides the identifier it
// documents, and still say nothing. A comment made only of these is a
// placeholder.
var fillerTokens = map[string]bool{
	"…": true, "todo": true, "fixme": true, "tbd": true, "xxx": true,
	"wip": true, "placeholder": true, "is": true, "are": true, "a": true,
	"an": true, "the": true,
}

// leadMarkers are the words that, as the first word of a doc comment, mark it
// as an unwritten note rather than documentation.
var leadMarkers = map[string]bool{"todo": true, "fixme": true, "tbd": true, "xxx": true, "wip": true}

// placeholderReason reports why doc, the raw comment text documenting ident,
// is a placeholder, or "" when it says something. It rejects an empty
// comment, the identifier alone, the identifier followed only by filler
// ("Foo ...", "Foo is ..."), and a comment that opens with a TODO-style
// marker. A real sentence that merely mentions TODO or "..." passes.
func placeholderReason(ident, doc string) string {
	words := commentWords(doc)
	if len(words) == 0 {
		return "empty comment"
	}
	if leadMarkers[trimWord(words[0])] {
		return "comment opens with " + strings.ToUpper(trimWord(words[0]))
	}
	rest := words
	if strings.TrimRight(words[0], ".,:;") == ident {
		rest = words[1:]
		if len(rest) == 0 {
			return "comment is only the identifier"
		}
		if leadMarkers[trimWord(rest[0])] {
			return "comment is the identifier then " + strings.ToUpper(trimWord(rest[0]))
		}
	}
	for _, w := range rest {
		if t := trimWord(w); t != "" && !fillerTokens[t] {
			return ""
		}
	}
	return "comment holds only filler after the identifier"
}

// trimWord lowercases w and strips surrounding punctuation, so "TODO:" and
// "..." compare as "todo" and "".
func trimWord(w string) string {
	return strings.ToLower(strings.Trim(w, ".,:;()[]"))
}

// commentWords strips comment markers from raw and splits it into words.
func commentWords(raw string) []string {
	var b strings.Builder
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "/*")
		line = strings.TrimSuffix(line, "*/")
		line = strings.TrimPrefix(line, "//")
		line = strings.TrimPrefix(strings.TrimSpace(line), "*")
		b.WriteString(line)
		b.WriteByte(' ')
	}
	return strings.Fields(b.String())
}
