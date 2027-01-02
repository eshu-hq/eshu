// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"fmt"
	"regexp"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

// SurfaceClass says who owns a graph surface name.
type SurfaceClass string

const (
	// SurfaceCore names a core-owned label, edge type, or finding kind. A
	// plugin needs a live ReducerGrant to touch it.
	SurfaceCore SurfaceClass = "core"
	// SurfaceNamespaced names a surface under the producer's own prefix. The
	// manifest declaration is the authorization; no grant is needed.
	SurfaceNamespaced SurfaceClass = "namespaced"
	// SurfaceDenied names a surface that is neither core nor under the
	// producer's prefix. Nothing may touch it.
	SurfaceDenied SurfaceClass = "denied"
)

var producerIDPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

// ProducerPrefix derives the namespace prefix for a producer ID: lowercase,
// "." and "-" mapped to "_", with a trailing "_". An ID that does not start
// with a lowercase letter has no prefix, so it can never own a namespaced
// label or edge type.
func ProducerPrefix(producerID string) (string, error) {
	if !producerIDPattern.MatchString(producerID) {
		return "", fmt.Errorf("%w: producer id %q cannot derive a namespace prefix", ErrConfig, producerID)
	}
	mapped := strings.NewReplacer(".", "_", "-", "_").Replace(producerID)
	return mapped + "_", nil
}

// ClassifySurface decides whether one label, edge type, or finding kind is
// core, namespaced to producerID, or denied.
//
//   - label: core when graph.IsRegisteredLabel; namespaced when it starts with
//     the producer prefix and names something after it.
//   - edge type: core when edgetype.IsRegistered; namespaced under the same
//     prefix rule.
//   - finding kind: core when it contains no "."; namespaced when it is
//     "<producerID>.<rest>".
//
// Core is decided first, so a registered name is never namespaced even if it
// happens to carry the prefix.
func ClassifySurface(producerID string, surface reducercontract.ReducerSurface, name string) SurfaceClass {
	switch surface {
	case reducercontract.ReducerSurfaceLabel:
		if graph.IsRegisteredLabel(name) {
			return SurfaceCore
		}
		return classifyPrefixed(producerID, name)
	case reducercontract.ReducerSurfaceEdgeType:
		if edgetype.IsRegistered(name) {
			return SurfaceCore
		}
		return classifyPrefixed(producerID, name)
	case reducercontract.ReducerSurfaceFindingKind:
		if name != "" && !strings.Contains(name, ".") {
			return SurfaceCore
		}
		if producerIDPattern.MatchString(producerID) {
			if rest, ok := strings.CutPrefix(name, producerID+"."); ok && rest != "" {
				return SurfaceNamespaced
			}
		}
		return SurfaceDenied
	default:
		return SurfaceDenied
	}
}

func classifyPrefixed(producerID, name string) SurfaceClass {
	prefix, err := ProducerPrefix(producerID)
	if err != nil {
		return SurfaceDenied
	}
	if rest, ok := strings.CutPrefix(name, prefix); ok && rest != "" {
		return SurfaceNamespaced
	}
	return SurfaceDenied
}
