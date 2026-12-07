// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

const maxCursorBytes = 2048

func encodeProviderCursor(c *terraformcatalog.ProviderCursor) (string, error) {
	if c == nil {
		return "", nil
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encode provider cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeProviderCursor(token string) (*terraformcatalog.ProviderCursor, error) {
	if len(token) > maxCursorBytes {
		return nil, requestError("cursor is invalid")
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, requestError("cursor is invalid")
	}
	var c terraformcatalog.ProviderCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, requestError("cursor is invalid")
	}
	return &c, nil
}

func encodeModuleCursor(c *terraformcatalog.ModuleCursor) (string, error) {
	if c == nil {
		return "", nil
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encode module cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeModuleCursor(token string) (*terraformcatalog.ModuleCursor, error) {
	if len(token) > maxCursorBytes {
		return nil, requestError("cursor is invalid")
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, requestError("cursor is invalid")
	}
	var c terraformcatalog.ModuleCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, requestError("cursor is invalid")
	}
	return &c, nil
}
