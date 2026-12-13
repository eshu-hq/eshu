// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package paging

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
)

const (
	// MaxTools is the largest number of definitions in one page.
	MaxTools = 50
	// MaxBytes is the ceiling on one page's serialized tools/list result.
	MaxBytes = 64 * 1024
)

// cursorVersion is the version of the encoded cursor payload.
const cursorVersion = 1

// envelopeBytes covers the result's own keys, punctuation, and next cursor
// around the serialized definitions.
const envelopeBytes = 128

// ErrInvalidCursor reports a tools/list request whose params or cursor cannot
// name a page. Callers answer it with JSON-RPC invalid params (-32602).
var ErrInvalidCursor = errors.New("invalid tools/list cursor")

// Page is one bounded part of a tool list.
type Page struct {
	// Tools are the page's definitions, a sub-slice of the listed slice.
	Tools []toolcontract.ToolDefinition
	// NextCursor is empty on the last page.
	NextCursor string
	// Offset is the position of the first definition in the whole list.
	Offset int
	// Bytes is the upper bound on the serialized result used for the ceiling.
	Bytes int
}

type cursorPayload struct {
	Version int `json:"v"`
	Offset  int `json:"offset"`
}

// List returns the page of tools that params selects. params is the raw
// tools/list params; absent, null, or without a cursor selects the first page.
func List(tools []toolcontract.ToolDefinition, params json.RawMessage) (Page, error) {
	offset, err := offsetFrom(params, len(tools))
	if err != nil {
		return Page{}, err
	}
	size := envelopeBytes
	end := offset
	for end < len(tools) && end-offset < MaxTools {
		raw, err := json.Marshal(tools[end])
		if err != nil {
			return Page{}, fmt.Errorf("marshal tool %q: %w", tools[end].Name, err)
		}
		next := size + len(raw) + 1 // the separating comma
		if end > offset && next > MaxBytes {
			break
		}
		size = next
		end++
	}
	slice := tools[offset:end]
	if len(slice) == 0 {
		slice = []toolcontract.ToolDefinition{}
	}
	page := Page{Tools: slice, Offset: offset, Bytes: size}
	if end < len(tools) {
		page.NextCursor = encodeCursor(end)
	}
	return page, nil
}

// offsetFrom reads the start position from params for a list of count tools.
func offsetFrom(params json.RawMessage, count int) (int, error) {
	if len(params) == 0 {
		return 0, nil
	}
	var request struct {
		Cursor *string `json:"cursor"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return 0, fmt.Errorf("%w: params: %w", ErrInvalidCursor, err)
	}
	if request.Cursor == nil {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(*request.Cursor)
	if err != nil {
		return 0, fmt.Errorf("%w: encoding: %w", ErrInvalidCursor, err)
	}
	var payload cursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return 0, fmt.Errorf("%w: payload: %w", ErrInvalidCursor, err)
	}
	// Re-encoding rejects another version, unknown fields, and any other
	// spelling this package never issued.
	if payload.Version != cursorVersion || encodeCursor(payload.Offset) != *request.Cursor {
		return 0, fmt.Errorf("%w: not issued by this server", ErrInvalidCursor)
	}
	if payload.Offset <= 0 || payload.Offset >= count {
		return 0, fmt.Errorf("%w: offset out of range", ErrInvalidCursor)
	}
	return payload.Offset, nil
}

// encodeCursor returns the opaque cursor for the page starting at offset.
func encodeCursor(offset int) string {
	// The payload is two ints, so marshaling cannot fail.
	raw, _ := json.Marshal(cursorPayload{Version: cursorVersion, Offset: offset})
	return base64.RawURLEncoding.EncodeToString(raw)
}
