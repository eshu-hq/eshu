// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"strings"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
)

// ExactImageDigest reports whether digest is a full sha256 content digest,
// the only ContainerImage identity this package anchors an edge on. It is the
// same rule the advisory group impact edges use.
func ExactImageDigest(digest string) bool {
	return advisorygroup.ExactImageDigest(strings.TrimSpace(digest))
}

func trimmed(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// nonBlank returns the trimmed value, or nil so the writer clears the
// property instead of storing an empty string.
func nonBlank(value string) any {
	if value = strings.TrimSpace(value); value == "" {
		return nil
	}
	return value
}

func optional(value *string) any {
	return nonBlank(trimmed(value))
}

func optionalInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func optionalBool(value *bool) any {
	if value == nil {
		return nil
	}
	return *value
}

func edgeLess(a, b Edge) bool {
	for _, pair := range [][2]string{
		{a.Type, b.Type},
		{a.TargetLabel, b.TargetLabel},
		{a.TargetKey, b.TargetKey},
		{a.TargetVersion, b.TargetVersion},
		{a.ViaDigest, b.ViaDigest},
	} {
		if pair[0] != pair[1] {
			return pair[0] < pair[1]
		}
	}
	return false
}
