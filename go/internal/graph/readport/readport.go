// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readport

import (
	"context"
	"fmt"
)

// GraphQuery is the read-only graph traversal surface used by reducer lookups,
// retirement graph adapters, and capture decorators. Implementations must
// permit concurrent Run calls.
type GraphQuery interface {
	Run(context.Context, string, map[string]any) ([]map[string]any, error)
	RunSingle(context.Context, string, map[string]any) (map[string]any, error)
}

// GraphConfiguredReader is the optional interface a GraphQuery implementation
// may satisfy to report whether it has a live driver or session factory wired,
// distinct from being merely non-nil.
type GraphConfiguredReader interface {
	GraphConfigured() bool
}

// GraphConfigured reports whether reader is non-nil and, when it implements
// GraphConfiguredReader, reports true.
func GraphConfigured(reader GraphQuery) bool {
	if reader == nil {
		return false
	}
	if configurable, ok := reader.(GraphConfiguredReader); ok {
		return configurable.GraphConfigured()
	}
	return true
}

// StringVal safely extracts a string from a map value. A missing key or nil
// yields "". A present non-string value is rendered with %v.
func StringVal(row map[string]any, key string) string {
	v, ok := row[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return fmt.Sprintf("%v", v)
	}
	return s
}
