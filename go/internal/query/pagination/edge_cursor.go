// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagination

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

const (
	// relationshipEdgeCursorVersion pins the wire format for relationship edge
	// keyset pagination tokens.
	relationshipEdgeCursorVersion = 1
	// relationshipEdgeCursorMaxLength bounds decoded token size before JSON
	// parsing so malformed inputs cannot allocate unbounded buffers.
	relationshipEdgeCursorMaxLength = 4096
)

// ErrInvalidRelationshipEdgeCursor indicates a malformed, empty, version-
// mismatched, or filter-mismatched relationship edges pagination token.
var ErrInvalidRelationshipEdgeCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

// RelationshipEdgeCursor identifies the last concrete edge returned by
// POST /api/v0/relationships/edges in deterministic
// (source_label, source_key, target_key) order (with NULL source anchor values
// sorted last, matching Neo4j ascending ORDER BY), bound to the requested verb
// and optional source_tool filter.
type RelationshipEdgeCursor struct {
	Verb        string
	SourceTool  string
	SourceLabel string
	SourceKey   string
	SourceNull  bool
	TargetKey   string
}

type relationshipEdgeCursorPayload struct {
	Version     int     `json:"v"`
	Verb        string  `json:"verb"`
	SourceTool  string  `json:"source_tool,omitempty"`
	SourceLabel string  `json:"source_label"`
	SourceKey   *string `json:"source_key"`
	SourceNull  bool    `json:"source_null,omitempty"`
	TargetKey   *string `json:"target_key"`
}

// EncodeRelationshipEdgeCursor serializes cursor into an opaque base64url JSON
// token without padding.
func EncodeRelationshipEdgeCursor(cursor RelationshipEdgeCursor) (string, error) {
	if cursor.Verb == "" || cursor.SourceLabel == "" {
		return "", ErrInvalidRelationshipEdgeCursor
	}
	if cursor.SourceNull && cursor.SourceKey != "" {
		return "", ErrInvalidRelationshipEdgeCursor
	}
	if !cursor.SourceNull && cursor.SourceKey == "" && cursor.TargetKey == "" {
		return "", ErrInvalidRelationshipEdgeCursor
	}
	sourceKey := cursor.SourceKey
	targetKey := cursor.TargetKey
	raw, err := json.Marshal(relationshipEdgeCursorPayload{
		Version:     relationshipEdgeCursorVersion,
		Verb:        cursor.Verb,
		SourceTool:  cursor.SourceTool,
		SourceLabel: cursor.SourceLabel,
		SourceKey:   &sourceKey,
		SourceNull:  cursor.SourceNull,
		TargetKey:   &targetKey,
	})
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > relationshipEdgeCursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), relationshipEdgeCursorMaxLength)
	}
	return token, nil
}

// DecodeRelationshipEdgeCursor validates and decodes an opaque base64url JSON
// cursor token against the active verb, source_tool filter, and allowed source
// anchor labels. It rejects empty, padded/malformed, unknown-field, trailing-
// data, wrong-version, and filter-mismatched tokens.
func DecodeRelationshipEdgeCursor(
	token string,
	verb string,
	sourceTool string,
	allowedSourceLabels []string,
) (RelationshipEdgeCursor, error) {
	if token == "" || strings.TrimSpace(token) != token || len(token) > relationshipEdgeCursorMaxLength {
		return RelationshipEdgeCursor{}, ErrInvalidRelationshipEdgeCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return RelationshipEdgeCursor{}, ErrInvalidRelationshipEdgeCursor
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" {
		return RelationshipEdgeCursor{}, ErrInvalidRelationshipEdgeCursor
	}
	var payload relationshipEdgeCursorPayload
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return RelationshipEdgeCursor{}, ErrInvalidRelationshipEdgeCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return RelationshipEdgeCursor{}, ErrInvalidRelationshipEdgeCursor
	}
	if payload.Version != relationshipEdgeCursorVersion ||
		payload.Verb != verb ||
		payload.SourceTool != sourceTool ||
		payload.SourceLabel == "" ||
		!slices.Contains(allowedSourceLabels, payload.SourceLabel) ||
		payload.SourceKey == nil ||
		payload.TargetKey == nil ||
		(payload.SourceNull && *payload.SourceKey != "") ||
		(!payload.SourceNull && *payload.SourceKey == "" && *payload.TargetKey == "") {
		return RelationshipEdgeCursor{}, ErrInvalidRelationshipEdgeCursor
	}
	return RelationshipEdgeCursor{
		Verb:        payload.Verb,
		SourceTool:  payload.SourceTool,
		SourceLabel: payload.SourceLabel,
		SourceKey:   *payload.SourceKey,
		SourceNull:  payload.SourceNull,
		TargetKey:   *payload.TargetKey,
	}, nil
}
