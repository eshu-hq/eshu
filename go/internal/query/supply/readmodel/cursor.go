// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	cursorVersion   = 1
	cursorMaxLength = 4096
)

var errBadCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

type sbomCursor struct {
	Version      int    `json:"v"`
	FilterDigest string `json:"f"`
	ScopeID      string `json:"s"`
	DocumentID   string `json:"d"`
	ComponentKey string `json:"k"`
}

type alertCursor struct {
	Version           int    `json:"v"`
	FilterDigest      string `json:"f"`
	ProviderUpdatedAt string `json:"u,omitempty"`
	HasUpdatedAt      bool   `json:"hu,omitempty"`
	AlertKey          string `json:"k"`
	ScopeID           string `json:"s"`
	Provider          string `json:"p"`
	RepositoryID      string `json:"r"`
}

func sbomFilterDigest(m SBOMComponentMatch) string {
	raw, _ := json.Marshal([]string{
		m.PURL, m.Ecosystem, m.PackageName, m.Version,
		m.SubjectDigest, m.License, m.RepositoryID, m.WorkloadID, m.ScopeID,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func alertFilterDigest(m ScanningAlertMatch) string {
	raw, _ := json.Marshal([]string{
		m.AlertKind, m.RepositoryID, m.State, m.Severity,
		m.RuleID, m.SecretType, m.Validity, m.Resolution, m.Provider, m.ScopeID,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeSBOMCursor(m SBOMComponentMatch, k SBOMComponentKeyset) (string, error) {
	raw, err := json.Marshal(sbomCursor{
		Version:      cursorVersion,
		FilterDigest: sbomFilterDigest(m),
		ScopeID:      k.ScopeID,
		DocumentID:   k.DocumentID,
		ComponentKey: k.ComponentKey,
	})
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > cursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), cursorMaxLength)
	}
	return token, nil
}

func decodeSBOMCursor(token string, m SBOMComponentMatch) (*SBOMComponentKeyset, error) {
	if token == "" || len(token) > cursorMaxLength {
		return nil, errBadCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadCursor
	}
	var c sbomCursor
	if err := decodeStrictJSON(raw, &c); err != nil {
		return nil, errBadCursor
	}
	if c.Version != cursorVersion || c.ScopeID == "" || c.DocumentID == "" || c.ComponentKey == "" ||
		c.FilterDigest != sbomFilterDigest(m) {
		return nil, errBadCursor
	}
	return &SBOMComponentKeyset{
		ScopeID:      c.ScopeID,
		DocumentID:   c.DocumentID,
		ComponentKey: c.ComponentKey,
	}, nil
}

func encodeAlertCursor(m ScanningAlertMatch, k ScanningAlertKeyset) (string, error) {
	payload := alertCursor{
		Version:      cursorVersion,
		FilterDigest: alertFilterDigest(m),
		AlertKey:     k.AlertKey,
		ScopeID:      k.ScopeID,
		Provider:     k.Provider,
		RepositoryID: k.RepositoryID,
	}
	if k.ProviderUpdatedAt != nil {
		payload.HasUpdatedAt = true
		payload.ProviderUpdatedAt = k.ProviderUpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > cursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), cursorMaxLength)
	}
	return token, nil
}

func decodeAlertCursor(token string, m ScanningAlertMatch) (*ScanningAlertKeyset, error) {
	if token == "" || len(token) > cursorMaxLength {
		return nil, errBadCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadCursor
	}
	var c alertCursor
	if err := decodeStrictJSON(raw, &c); err != nil {
		return nil, errBadCursor
	}
	if c.Version != cursorVersion || c.AlertKey == "" || c.ScopeID == "" || c.RepositoryID == "" ||
		c.FilterDigest != alertFilterDigest(m) {
		return nil, errBadCursor
	}
	key := &ScanningAlertKeyset{
		AlertKey:     c.AlertKey,
		ScopeID:      c.ScopeID,
		Provider:     c.Provider,
		RepositoryID: c.RepositoryID,
	}
	if c.HasUpdatedAt {
		parsed, err := time.Parse(time.RFC3339Nano, c.ProviderUpdatedAt)
		if err != nil {
			return nil, errBadCursor
		}
		ts := parsed.UTC()
		key.ProviderUpdatedAt = &ts
	}
	return key, nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errBadCursor
	}
	return nil
}
