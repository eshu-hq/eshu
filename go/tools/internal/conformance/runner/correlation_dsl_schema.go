// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"gopkg.in/yaml.v3"
)

func checkSchemaValidation(run *correlationDSLRun) (string, error) {
	valid := append([]string(nil), run.corpus.ValidPacks...)
	if run.targetPack != "" {
		valid = []string{run.targetPack}
	}
	if len(valid) == 0 {
		return "", fmt.Errorf("schema-validation has zero packs to decode")
	}

	seen := map[string]struct{}{}
	checked := 0
	for _, rel := range valid {
		path := run.resolvePath(rel)
		if run.targetPack != "" && (rel == run.targetPack || path == run.targetPack) {
			path = run.targetPack
		}
		if _, dup := seen[path]; dup {
			continue
		}
		seen[path] = struct{}{}
		p, data, err := run.loadPack(path)
		if err != nil {
			return "", err
		}
		if err := p.Validate(); err != nil {
			return "", fmt.Errorf("%s: Validate() = %w", path, err)
		}
		first, err := p.Digest()
		if err != nil {
			return "", fmt.Errorf("%s: Digest() = %w", path, err)
		}
		second, err := p.Digest()
		if err != nil {
			return "", fmt.Errorf("%s: second Digest() = %w", path, err)
		}
		if first != second {
			return "", fmt.Errorf("%s: Digest() is not stable (%s vs %s)", path, first, second)
		}
		jsonBytes, err := yamlPackToJSON(data)
		if err != nil {
			return "", fmt.Errorf("%s: re-encode as JSON: %w", path, err)
		}
		fromJSON, err := pack.Decode(jsonBytes)
		if err != nil {
			return "", fmt.Errorf("%s: Decode(JSON re-encoding) = %w", path, err)
		}
		jsonDigest, err := fromJSON.Digest()
		if err != nil {
			return "", fmt.Errorf("%s: JSON Digest() = %w", path, err)
		}
		if jsonDigest != first {
			return "", fmt.Errorf("%s: YAML digest %s != JSON digest %s", path, first, jsonDigest)
		}
		checked++
	}

	rejected := 0
	for i, data := range run.invalidPackBytes {
		if _, err := pack.Decode(data); err == nil {
			return "", fmt.Errorf("synthetic invalid pack %d decoded successfully, want rejection", i)
		}
		rejected++
	}
	for _, rel := range run.invalidPacks {
		path := rel
		if !filepath.IsAbs(rel) {
			path = run.resolvePath(rel)
		}
		// #nosec G304 -- offline conformance CLI reads local invalid pack fixture files from the configured corpus
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read invalid pack %s: %w", path, err)
		}
		if _, err := pack.Decode(data); err == nil {
			return "", fmt.Errorf("invalid pack %s decoded successfully, want rejection", path)
		}
		rejected++
	}
	if rejected == 0 {
		return "", fmt.Errorf("schema-validation rejected zero invalid packs")
	}
	return fmt.Sprintf("validated %d pack(s) and rejected %d invalid/unbounded pack(s)", checked, rejected), nil
}

func yamlPackToJSON(data []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "{") {
		return data, nil
	}
	var generic any
	if err := yaml.Unmarshal(data, &generic); err != nil {
		return nil, fmt.Errorf("unmarshal pack YAML: %w", err)
	}
	encoded, err := json.Marshal(generic)
	if err != nil {
		return nil, fmt.Errorf("marshal pack JSON: %w", err)
	}
	return encoded, nil
}
