// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fields

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	// MaxFields is the most field paths one request may name.
	MaxFields = 64
	// MaxDepth is the most dot-separated segments one field path may have.
	MaxDepth = 4
	// maxPathBytes bounds one path so a rejection never echoes a large value.
	maxPathBytes = 128
)

// QueryParameter is the HTTP query parameter that carries a comma-separated
// field list.
const QueryParameter = "fields"

// Set is a validated sparse fieldset. The zero value selects everything.
type Set struct {
	root tree
}

// tree maps a path segment to the segments requested below it. A nil subtree
// selects the whole value.
type tree map[string]tree

// Parse validates paths and builds a Set. No paths yields the empty Set.
func Parse(paths []string) (Set, error) {
	if len(paths) > MaxFields {
		return Set{}, fmt.Errorf("fields accepts at most %d paths, got %d", MaxFields, len(paths))
	}
	root := tree{}
	for index, path := range paths {
		if len(path) > maxPathBytes {
			return Set{}, fmt.Errorf("fields[%d] is longer than %d bytes", index, maxPathBytes)
		}
		segments := strings.Split(path, ".")
		if len(segments) > MaxDepth {
			return Set{}, fmt.Errorf("fields[%d] %q is deeper than %d segments", index, path, MaxDepth)
		}
		for _, segment := range segments {
			if !validSegment(segment) {
				return Set{}, fmt.Errorf("fields[%d] %q must be dot-separated names of letters, digits, '_' or '-'", index, path)
			}
		}
		root.add(segments)
	}
	if len(root) == 0 {
		return Set{}, nil
	}
	return Set{root: root}, nil
}

// FromRequest reads the fields query parameter of r. Repeated parameters and
// comma-separated values combine; blank entries are ignored.
func FromRequest(r *http.Request) (Set, error) {
	if r == nil || r.URL == nil || !strings.Contains(r.URL.RawQuery, QueryParameter) {
		return Set{}, nil
	}
	var paths []string
	for _, value := range r.URL.Query()[QueryParameter] {
		for _, path := range strings.Split(value, ",") {
			if path = strings.TrimSpace(path); path != "" {
				paths = append(paths, path)
			}
		}
	}
	return Parse(paths)
}

// Empty reports whether s selects everything.
func (s Set) Empty() bool { return len(s.root) == 0 }

func validSegment(segment string) bool {
	if segment == "" {
		return false
	}
	for _, char := range segment {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9', char == '_', char == '-':
		default:
			return false
		}
	}
	return true
}

// add merges one path into t. A shorter path wins over a longer one below it.
func (t tree) add(segments []string) {
	head, rest := segments[0], segments[1:]
	child, present := t[head]
	switch {
	case len(rest) == 0:
		t[head] = nil
	case present && child == nil:
	default:
		if child == nil {
			child = tree{}
			t[head] = child
		}
		child.add(rest)
	}
}
