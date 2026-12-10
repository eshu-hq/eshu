// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

const (
	assetCursorVersion   = 1
	assetCursorMaxLength = 4096
)

// errBadAssetCursor maps to 400: the cursor is malformed, from another
// version, or was minted for different filters.
var errBadAssetCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

// assetCursor is the opaque keyset token. Field names are short and the
// decoder rejects unknown fields, so a hand-edited token fails closed.
type assetCursor struct {
	Version          int    `json:"v"`
	FilterDigest     string `json:"f"`
	AssetKind        string `json:"k"`
	Provider         string `json:"p"`
	SourceInstanceID string `json:"si"`
	Title            string `json:"t"`
	AssetID          string `json:"id"`
	ScopeID          string `json:"sc"`
}

// assetFilterDigest binds a cursor to the caller-visible filter values.
// Graph-resolved BoundKeys are excluded because they derive from WorkloadID,
// RepoID, and PagerDutyServiceID.
func assetFilterDigest(m AssetMatch) string {
	kinds := slices.Clone(m.AssetKinds)
	slices.Sort(kinds)
	parts := []string{
		strings.Join(kinds, ","),
		m.AssetKind,
		m.Query,
		m.Provider,
		m.State,
		m.Severity,
		m.Namespace,
		m.ServiceName,
		m.ScopeID,
		m.WorkloadID,
		m.RepoID,
		m.PagerDutyServiceID,
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeAssetCursor(m AssetMatch, k AssetKeyset) (string, error) {
	raw, err := json.Marshal(assetCursor{
		Version:          assetCursorVersion,
		FilterDigest:     assetFilterDigest(m),
		AssetKind:        k.AssetKind,
		Provider:         k.Provider,
		SourceInstanceID: k.SourceInstanceID,
		Title:            k.Title,
		AssetID:          k.AssetID,
		ScopeID:          k.ScopeID,
	})
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > assetCursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), assetCursorMaxLength)
	}
	return token, nil
}

func decodeAssetCursor(token string, m AssetMatch) (*AssetKeyset, error) {
	if token == "" || len(token) > assetCursorMaxLength {
		return nil, errBadAssetCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadAssetCursor
	}
	var c assetCursor
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, errBadAssetCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errBadAssetCursor
	}
	if c.Version != assetCursorVersion || c.AssetKind == "" || c.AssetID == "" || c.ScopeID == "" ||
		c.FilterDigest != assetFilterDigest(m) {
		return nil, errBadAssetCursor
	}
	return &AssetKeyset{
		AssetKind:        c.AssetKind,
		Provider:         c.Provider,
		SourceInstanceID: c.SourceInstanceID,
		Title:            c.Title,
		AssetID:          c.AssetID,
		ScopeID:          c.ScopeID,
	}, nil
}
