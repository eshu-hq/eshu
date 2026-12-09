// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	resourceCursorVersion   = 1
	resourceCursorMaxLength = 4096
)

// errBadResourceCursor maps to 400: the cursor is malformed, from another
// version, or was minted for different filters.
var errBadResourceCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

// resourceCursor is the opaque keyset token. Field names are short and the
// decoder rejects unknown fields, so a hand-edited token fails closed.
type resourceCursor struct {
	Version      int    `json:"v"`
	FilterDigest string `json:"f"`
	ClusterID    string `json:"c"`
	Namespace    string `json:"ns"`
	Kind         string `json:"k"`
	Name         string `json:"n"`
	ObjectID     string `json:"o"`
}

// resourceFilterDigest binds a cursor to the caller-visible filter values.
// The graph-resolved repo binding keys are excluded: they derive from RepoID.
func resourceFilterDigest(m ResourceMatch) string {
	parts := []string{
		m.ClusterID, m.Namespace, m.Kind, m.Query, fmt.Sprint(m.HasLabel), m.LabelKey, m.LabelValue,
		m.ImageRef, m.ServiceAccount, m.NodeName, m.WorkloadID, m.Environment, m.RepoID,
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeResourceCursor(m ResourceMatch, k ResourceKeyset) (string, error) {
	raw, err := json.Marshal(resourceCursor{
		Version: resourceCursorVersion, FilterDigest: resourceFilterDigest(m),
		ClusterID: k.ClusterID, Namespace: k.Namespace, Kind: k.Kind, Name: k.Name, ObjectID: k.ObjectID,
	})
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > resourceCursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), resourceCursorMaxLength)
	}
	return token, nil
}

func decodeResourceCursor(token string, m ResourceMatch) (*ResourceKeyset, error) {
	if token == "" || len(token) > resourceCursorMaxLength {
		return nil, errBadResourceCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadResourceCursor
	}
	var c resourceCursor
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, errBadResourceCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errBadResourceCursor
	}
	if c.Version != resourceCursorVersion || c.ClusterID == "" || c.ObjectID == "" ||
		c.FilterDigest != resourceFilterDigest(m) {
		return nil, errBadResourceCursor
	}
	return &ResourceKeyset{
		ClusterID: c.ClusterID, Namespace: c.Namespace, Kind: c.Kind, Name: c.Name, ObjectID: c.ObjectID,
	}, nil
}
