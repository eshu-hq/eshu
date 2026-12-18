// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package page

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// CloudResourceCursor holds the keyset continuation fields for one row of
// list_cloud_resources, captured before optional fields projection so
// budget trimming can still re-mint a valid next_cursor when fields omitted
// id or resource_type.
type CloudResourceCursor struct {
	AfterResourceType string
	AfterID           string
}

// SnapshotCloudResourceCursors captures each resource row's (resource_type, id)
// keyset cursor from an unprojected list_cloud_resources data payload.
func SnapshotCloudResourceCursors(data any) []CloudResourceCursor {
	obj, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	rows, ok := obj["resources"].([]any)
	if !ok || len(rows) == 0 {
		return nil
	}
	cursors := make([]CloudResourceCursor, len(rows))
	for i, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := row["id"].(string)
		rt, _ := row["resource_type"].(string)
		cursors[i] = CloudResourceCursor{
			AfterResourceType: strings.TrimSpace(rt),
			AfterID:           strings.TrimSpace(id),
		}
	}
	return cursors
}

// CloudResourceKeysetCursor returns a KeysetCursor callback for
// list_cloud_resources that reads {after_resource_type, after_id} from the last
// retained row, falling back to preProjected when fields projection stripped
// those columns. Returns ok=false if after_id is empty (fail closed).
func CloudResourceKeysetCursor(preProjected []CloudResourceCursor) func(lastRow map[string]any, lastIndex int) (map[string]any, bool) {
	return func(lastRow map[string]any, lastIndex int) (map[string]any, bool) {
		var afterID, afterResourceType string
		if lastRow != nil {
			if s, ok := lastRow["id"].(string); ok {
				afterID = strings.TrimSpace(s)
			}
			if s, ok := lastRow["resource_type"].(string); ok {
				afterResourceType = strings.TrimSpace(s)
			}
		}
		if lastIndex >= 0 && lastIndex < len(preProjected) {
			if afterID == "" {
				afterID = preProjected[lastIndex].AfterID
			}
			if afterResourceType == "" {
				afterResourceType = preProjected[lastIndex].AfterResourceType
			}
		}
		if afterID == "" {
			return nil, false
		}
		return map[string]any{
			"after_resource_type": afterResourceType,
			"after_id":            afterID,
		}, true
	}
}

func trimKeyset(in Input, data map[string]any, rows []any) (Output, bool) {
	cursorFor := func(keep int) (map[string]any, bool) {
		lastRow, ok := rows[keep-1].(map[string]any)
		if !ok {
			return nil, false
		}
		cursor, ok := in.KeysetCursor(lastRow, keep-1)
		if !ok || len(cursor) == 0 {
			return nil, false
		}
		return cursor, true
	}
	candidate := func(keep int) (*querycontract.ResponseEnvelope, bool) {
		cursor, ok := cursorFor(keep)
		if !ok {
			return nil, false
		}
		return envelopeForKeyset(in, data, rows[:keep], len(rows), cursor), true
	}
	fits := func(keep int) bool {
		env, ok := candidate(keep)
		if !ok {
			return false
		}
		size := in.Size(env)
		return size > 0 && size <= in.Budget
	}
	if !fits(1) {
		return Output{}, false
	}
	keep, over := 1, len(rows)
	for over-keep > 1 {
		middle := keep + (over-keep)/2
		if fits(middle) {
			keep = middle
		} else {
			over = middle
		}
	}
	out, ok := candidate(keep)
	if !ok {
		return Output{}, false
	}
	return Output{Envelope: out, Returned: keep, Available: len(rows)}, true
}

func envelopeForKeyset(in Input, data map[string]any, kept []any, available int, cursor map[string]any) *querycontract.ResponseEnvelope {
	keep := len(kept)
	out := maps.Clone(data)
	out[in.Collection] = kept
	out["count"] = keep
	out["truncated"] = true
	delete(out, "next_offset")
	out["next_cursor"] = maps.Clone(cursor)
	if pagination, ok := data["pagination"].(map[string]any); ok {
		block := maps.Clone(pagination)
		block["returned"] = keep
		block["has_more"] = true
		nextArgs, _ := pagination["next_args"].(map[string]any)
		nextArgs = maps.Clone(nextArgs)
		if nextArgs == nil {
			nextArgs = make(map[string]any, len(cursor))
		}
		maps.Copy(nextArgs, cursor)
		block["next_args"] = nextArgs
		out["pagination"] = block
	}
	out["budget_page"] = map[string]any{
		"reason":         Reason,
		"budget_bytes":   in.Budget,
		"rows_returned":  keep,
		"rows_available": available,
	}
	advice := hints(data)
	if call, ok := nextKeysetCall(in.Tool, in.Args, cursor); ok {
		advice["recommended_next_calls"] = []any{call}
	}
	out[HintsKey] = advice
	recountClipped(out, "source_cache_clipped_rows", "source_cache_clipped", kept)
	recountClipped(out, "docstring_clipped_rows", "docstring_clipped", kept)

	truth := *in.Envelope.Truth
	truth.Truncated = true
	truth.Omissions = append(append([]querycontract.TruthOmission(nil), truth.Omissions...), querycontract.TruthOmission{
		Section: in.Collection,
		Detail:  Reason,
		Total:   available,
	})
	return &querycontract.ResponseEnvelope{Data: out, Truth: &truth, Error: in.Envelope.Error}
}

func nextKeysetCall(tool string, args, cursor map[string]any) (map[string]any, bool) {
	next := make(map[string]any, len(args)+len(cursor))
	maps.Copy(next, args)
	maps.Copy(next, cursor)
	encoded, err := json.Marshal(next)
	if err != nil || len(encoded) > maxEchoedArgumentBytes {
		return nil, false
	}
	return map[string]any{"tool": tool, "arguments": next}, true
}
