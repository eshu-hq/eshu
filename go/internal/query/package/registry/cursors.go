// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

type packageListCursor struct {
	AnchorPackageID string `json:"anchor_package_id,omitempty"`
	AnchorEcosystem string `json:"anchor_ecosystem,omitempty"`
	AnchorName      string `json:"anchor_name,omitempty"`
	NormalizedName  string `json:"normalized_name,omitempty"`
	NameNull        bool   `json:"name_null,omitempty"`
	PackageID       string `json:"package_id"`
}

type versionListCursor struct {
	AnchorPackageID string `json:"anchor_package_id"`
	Version         string `json:"version,omitempty"`
	VersionNull     bool   `json:"version_null,omitempty"`
	VersionID       string `json:"version_id"`
}

func encodePackageListCursor(anchorPkgID, anchorEco, anchorName, normName string, nameNull bool, pkgID string) (string, error) {
	if pkgID == "" {
		return "", fmt.Errorf("invalid package cursor: missing package_id")
	}
	payload, err := json.Marshal(packageListCursor{
		AnchorPackageID: anchorPkgID,
		AnchorEcosystem: anchorEco,
		AnchorName:      anchorName,
		NormalizedName:  normName,
		NameNull:        nameNull,
		PackageID:       pkgID,
	})
	if err != nil {
		return "", fmt.Errorf("encode package cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodePackageListCursor(raw, anchorPkgID, anchorEco, anchorName string) (*packageListCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid cursor: malformed base64url token")
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	var cur packageListCursor
	if err := dec.Decode(&cur); err != nil {
		return nil, fmt.Errorf("invalid cursor: malformed cursor payload")
	}
	if cur.PackageID == "" || (cur.NameNull && cur.NormalizedName != "") {
		return nil, fmt.Errorf("invalid cursor: missing or contradictory keyset fields")
	}
	if cur.AnchorPackageID != anchorPkgID || cur.AnchorEcosystem != anchorEco || cur.AnchorName != anchorName {
		return nil, fmt.Errorf("invalid cursor: cursor does not match query filters")
	}
	return &cur, nil
}

func encodeVersionListCursor(anchorPkgID, version string, versionNull bool, versionID string) (string, error) {
	if anchorPkgID == "" || versionID == "" {
		return "", fmt.Errorf("invalid version cursor: missing anchor or version_id")
	}
	payload, err := json.Marshal(versionListCursor{
		AnchorPackageID: anchorPkgID,
		Version:         version,
		VersionNull:     versionNull,
		VersionID:       versionID,
	})
	if err != nil {
		return "", fmt.Errorf("encode version cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeVersionListCursor(raw, anchorPkgID string) (*versionListCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid cursor: malformed base64url token")
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	var cur versionListCursor
	if err := dec.Decode(&cur); err != nil {
		return nil, fmt.Errorf("invalid cursor: malformed cursor payload")
	}
	if cur.VersionID == "" || (cur.VersionNull && cur.Version != "") {
		return nil, fmt.Errorf("invalid cursor: missing or contradictory keyset fields")
	}
	if cur.AnchorPackageID != anchorPkgID {
		return nil, fmt.Errorf("invalid cursor: cursor does not match package_id")
	}
	return &cur, nil
}

func rawRowPropertyNull(row map[string]any, key string) bool {
	val, ok := row[key]
	return !ok || val == nil
}
