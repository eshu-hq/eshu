// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	consoleRouteStartPattern = regexp.MustCompile(`<Route[\s/>]`)
	// consoleCommentPattern matches the comment forms that can hide or unbalance
	// a route: whole-line "//" and "/*" comments and JSX "{/* */}" comments. A
	// "/*" elsewhere is left alone, because a splat path such as "/files/*"
	// contains one.
	consoleCommentPattern = regexp.MustCompile(`(?m)^[ \t]*//[^\n]*|^[ \t]*/\*(?s:.*?)\*/|\{\s*/\*(?s:.*?)\*/`)
)

// consoleRouteOpeningTags returns the text of every <Route> opening tag in a
// router source file, from "<Route" through its own ">" or "/>". Elements
// nested inside a prop, including self-closing ones, belong to the tag; child
// routes get their own entry. A tag it cannot delimit is an error, so a route
// never drops out of the inventory silently.
func consoleRouteOpeningTags(source string) ([]string, error) {
	source = consoleCommentPattern.ReplaceAllStringFunc(source, blankConsoleComment)
	var tags []string
	for _, start := range consoleRouteStartPattern.FindAllStringIndex(source, -1) {
		end, err := openingTagEnd(source, start[0]+len("<Route"))
		if err != nil {
			line := 1 + strings.Count(source[:start[0]], "\n")
			return nil, fmt.Errorf("<Route> tag near line %d: %w", line, err)
		}
		tags = append(tags, source[start[0]:end])
	}
	return tags, nil
}

// blankConsoleComment removes a comment but keeps its newlines, so reported
// line numbers match the file, and keeps a JSX comment's opening brace, so the
// brace count stays balanced.
func blankConsoleComment(comment string) string {
	blank := strings.Repeat("\n", strings.Count(comment, "\n"))
	if strings.HasPrefix(comment, "{") {
		return "{" + blank
	}
	return blank
}

// openingTagEnd returns the index just past the ">" that closes the JSX tag
// whose attributes start at from: the first one outside every {expression} and
// string literal.
func openingTagEnd(source string, from int) (int, error) {
	depth := 0
	var quote, previous byte
	for i := from; i < len(source); i++ {
		c := source[i]
		if quote != 0 {
			switch c {
			case '\\':
				i++
			case quote:
				quote, previous = 0, c
			}
			continue
		}
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		case '"', '\'', '`':
			// Inside braces a quote may also be JSX text ("Can't"), so it opens
			// a string only where an attribute value or expression can start.
			if depth == 0 || strings.IndexByte("=({[,?:+&|", previous) >= 0 {
				quote = c
			}
		case '{':
			depth++
		case '}':
			if depth == 0 {
				return 0, errors.New("unmatched closing brace")
			}
			depth--
		case '>':
			if depth == 0 {
				return i + 1, nil
			}
		}
		previous = c
	}
	return 0, errors.New("unterminated opening tag")
}
