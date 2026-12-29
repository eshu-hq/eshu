// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	tfconfigstate "github.com/eshu-hq/eshu/go/internal/contract/drift/tf"
	"github.com/eshu-hq/eshu/go/internal/security/redact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// stateRowFromCollectorPayload decodes one terraform_state_resource fact
// payload into a ResourceRow. The collector emits classified attributes as a
// nested map[string]any (resources.go:173-181); flattenStateAttributes
// recursively produces a flat dot-path map[string]string so the classifier's
// attribute-drift dispatch can compare against the parser-emitted config-side
// dot-paths (terraform_resource_attributes.go).
//
// ctx and logger are threaded into flattenStateAttributes so the first-wins
// truncation log can attach to the calling request scope. A nil logger
// silently drops the log line (matches logPriorConfigWalk); a nil ctx is not
// supported by callers (the loader always has a request context).
//
// Returns (nil, false) when the address is blank or the payload fails to
// decode. The caller surfaces decode failures via logDecodeFailure;
// successful decodes with an empty address are a parser invariant violation
// and intentionally silent (they cannot become drift candidates).
func stateRowFromCollectorPayload(
	ctx context.Context,
	logger *slog.Logger,
	address string,
	payload []byte,
	lineageRotation bool,
) (*tfconfigstate.ResourceRow, bool) {
	address = strings.TrimSpace(address)
	if address == "" {
		return nil, false
	}
	var decoded struct {
		Address    string         `json:"address"`
		Type       string         `json:"type"`
		Attributes map[string]any `json:"attributes"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return nil, false
		}
	}
	row := &tfconfigstate.ResourceRow{
		Address:         address,
		ResourceType:    strings.TrimSpace(decoded.Type),
		LineageRotation: lineageRotation,
	}
	if len(decoded.Attributes) > 0 {
		flat := map[string]string{}
		flattenStateAttributes(ctx, logger, decoded.Attributes, "", flat)
		if len(flat) > 0 {
			row.Attributes = flat
		}
	}
	return row, true
}

// flattenStateAttributes recursively walks a Terraform-state attributes value
// and emits flat dot-path keys to mirror the parser's config-side encoding
// (terraform_resource_attributes.go). Rules applied in order:
//
//  1. map[string]any: recurse on each child with path "<prefix>.<key>" (or
//     "<key>" at the root).
//  2. []any of length >= 1 whose first element is map[string]any: recurse into
//     the FIRST element only. Singleton repeated blocks (versioning, the SSE
//     chain, logging, …) wrap their object in a length-1 array and are silent.
//     Multi-element repeated blocks (len > 1) fall under the same first-wins
//     policy applied by the parser's seenBlockTypes guard, AND emit a debug
//     log so the dropped signal is observable. The two sub-cases share code
//     but diverge in observability: singleton stays silent because no signal
//     is dropped; multi-element logs because rules 2+ are discarded.
//  3. []any of primitives or empty []any: emit out[prefix] =
//     CoerceJSONString(value).
//  4. Any other scalar / nil: emit out[prefix] = CoerceJSONString(value).
//
// A blank prefix at a non-map case emits nothing — there is no key to attach
// to. The recursive shape preserves the existing top-level behavior for
// scalars at root because case 1 routes top-level scalars through case 4 with
// prefix=key.
//
// The truncation log uses telemetry.LogKeyDriftMultiElement* keys. A nil
// logger drops the line; the truncation itself still applies.
func flattenStateAttributes(
	ctx context.Context,
	logger *slog.Logger,
	value any,
	prefix string,
	out map[string]string,
) {
	// A redaction marker is a map, so recursing into it would turn one redacted
	// attribute into `<attr>.marker`, `<attr>.reason`, `<attr>.source` and lose the
	// literal key entirely. classifyAttributeDrift happens to skip the attribute
	// today because that literal key is then missing, but nothing asserts it and
	// the leaves are one allowlist entry away from being compared as declared
	// values. Treat the marker as absent, matching comparableScalarAttr on the
	// cloudruntime side (#5859).
	if redact.IsRedactedValue(value) {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			childPath := key
			if prefix != "" {
				childPath = prefix + "." + key
			}
			flattenStateAttributes(ctx, logger, child, childPath, out)
		}
	case []any:
		if len(typed) >= 1 {
			if obj, isMap := typed[0].(map[string]any); isMap {
				if len(typed) > 1 && logger != nil {
					logger.LogAttrs(
						ctx, slog.LevelDebug,
						"drift state flatten truncated multi-element repeated block",
						slog.String(telemetry.LogKeyDriftMultiElementPrefix, prefix),
						slog.Int(telemetry.LogKeyDriftMultiElementCount, len(typed)),
						slog.String(telemetry.LogKeyDriftMultiElementSource, "state_flatten"),
					)
				}
				flattenStateAttributes(ctx, logger, obj, prefix, out)
				return
			}
		}
		if prefix != "" {
			out[prefix] = CoerceJSONString(typed)
		}
	default:
		if prefix != "" {
			out[prefix] = CoerceJSONString(value)
		}
	}
}
