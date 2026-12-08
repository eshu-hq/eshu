// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	cursorVersion   = 1
	maxCursorLength = 4096
)

var errBadCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

// CursorKey identifies the last returned item in deterministic sort order
// (kind, resource_type, name, uid) bound to the canonical repo and filter digest.
type CursorKey struct {
	Version      int    `json:"v"`
	RepoID       string `json:"repo_id"`
	FilterDigest string `json:"f"`
	Kind         string `json:"kind"`
	ResourceType string `json:"rt,omitempty"`
	Name         string `json:"name,omitempty"`
	UID          string `json:"uid"`
}

func encodeCursor(key CursorKey) (string, error) {
	key.Version = cursorVersion
	raw, err := json.Marshal(key)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > maxCursorLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), maxCursorLength)
	}
	return token, nil
}

func decodeCursor(token string) (CursorKey, error) {
	if token == "" || len(token) > maxCursorLength {
		return CursorKey{}, errBadCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return CursorKey{}, errBadCursor
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" {
		return CursorKey{}, errBadCursor
	}
	var key CursorKey
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&key); err != nil {
		return CursorKey{}, errBadCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return CursorKey{}, errBadCursor
	}
	if key.Version != cursorVersion || key.RepoID == "" || key.FilterDigest == "" || key.Kind == "" || key.UID == "" {
		return CursorKey{}, errBadCursor
	}
	switch key.Kind {
	case KindCloudResource, KindTerraformStateResource, KindDNSRecord:
	default:
		return CursorKey{}, errBadCursor
	}
	return key, nil
}
