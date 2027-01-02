// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	"embed"
	"fmt"
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// EmbeddedPacks holds the 14 shipped first-party correlation-pack/v1 YAML
// definitions embedded at build time.
//
//go:embed packs/*.yaml
var EmbeddedPacks embed.FS

// LoadPack reads and strictly decodes one embedded correlation-pack/v1 YAML
// file by pack name (without extension).
func LoadPack(name string) (pack.Pack, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\.") {
		return pack.Pack{}, fmt.Errorf("invalid embedded correlation pack name %q", name)
	}
	raw, err := EmbeddedPacks.ReadFile(path.Join("packs", trimmed+".yaml"))
	if err != nil {
		return pack.Pack{}, fmt.Errorf("read embedded correlation pack %q: %w", trimmed, err)
	}
	decoded, err := pack.Decode(raw)
	if err != nil {
		return pack.Pack{}, fmt.Errorf("decode embedded correlation pack %q: %w", trimmed, err)
	}
	if decoded.Metadata.Name != trimmed {
		return pack.Pack{}, fmt.Errorf("embedded correlation pack %q declares metadata.name %q", trimmed, decoded.Metadata.Name)
	}
	return decoded, nil
}

func mustLoadPack(name string) pack.Pack {
	p, err := LoadPack(name)
	if err != nil {
		panic(fmt.Sprintf("correlation/rules: %v", err))
	}
	return p
}
