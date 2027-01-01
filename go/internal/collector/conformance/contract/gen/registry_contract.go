// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type registryShard struct {
	Kind          string   `yaml:"kind"`
	PayloadSchema string   `yaml:"payload_schema"`
	Producers     []string `yaml:"producers"`
}

type payloadSchema struct {
	Required []string `json:"required"`
}

func writeContractFromRegistry(repoRoot, specPath string, check bool, stdout ioWriter) error {
	spec, err := contractFromRegistry(repoRoot)
	if err != nil {
		return err
	}
	rendered, err := renderContractYAML(spec)
	if err != nil {
		return err
	}
	if check {
		current, err := os.ReadFile(specPath) // #nosec G304 -- reads the committed generated contract path
		if err != nil {
			return fmt.Errorf("read collector fact contract: %w", err)
		}
		if !bytes.Equal(current, rendered) {
			return fmt.Errorf("generated file %s is stale; run scripts/generate/collector-fact-contract.sh", specPath)
		}
		_, _ = fmt.Fprintln(stdout, "contract-gen: collector fact contract is current")
		return nil
	}
	if err := os.WriteFile(specPath, rendered, 0o644); err != nil { // #nosec G306 -- generated spec file
		return fmt.Errorf("write collector fact contract: %w", err)
	}
	_, _ = fmt.Fprintf(stdout, "contract-gen: wrote %s\n", specPath)
	return nil
}

type ioWriter interface {
	Write([]byte) (int, error)
}

func contractFromRegistry(repoRoot string) (*contractSpec, error) {
	shardRoot := filepath.Join(repoRoot, "specs", "generated", "fact-kind-registry-contracts.d", "kinds")
	schemaRoot, err := factschemaSchemaDir(repoRoot)
	if err != nil {
		return nil, err
	}
	collectors := map[string]collectorSpec{}
	err = filepath.WalkDir(shardRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("registry shard %s is not a regular file", path)
		}
		raw, err := os.ReadFile(path) // #nosec G304,G122 -- WalkDir stays under the committed shard root and symlink entries are rejected above
		if err != nil {
			return fmt.Errorf("read registry shard: %w", err)
		}
		var shard registryShard
		if err := yaml.Unmarshal(raw, &shard); err != nil {
			return fmt.Errorf("decode registry shard %s: %w", path, err)
		}
		if strings.TrimSpace(shard.Kind) == "" {
			return fmt.Errorf("registry shard %s missing kind", path)
		}
		keys, err := requiredPayloadKeys(schemaRoot, shard.PayloadSchema)
		if err != nil {
			return err
		}
		for _, producer := range shard.Producers {
			if !strings.HasPrefix(producer, "collector-") {
				continue
			}
			kind := collectorKindFromProducer(producer)
			col := collectors[kind]
			col.CollectorKind = kind
			if col.FactKinds == nil {
				col.FactKinds = map[string]factSpec{}
			}
			col.FactKinds[shard.Kind] = factSpec{RequiredPayloadKeys: keys}
			collectors[kind] = col
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk fact-kind registry shards: %w", err)
	}
	if len(collectors) == 0 {
		return nil, fmt.Errorf("fact-kind registry produced no collector contracts")
	}
	return &contractSpec{Version: supportedVersion, Collectors: collectors}, nil
}

func factschemaSchemaDir(repoRoot string) (string, error) {
	cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "github.com/eshu-hq/eshu-sdk/factschema")
	cmd.Dir = filepath.Join(repoRoot, "go")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("resolve factschema module dir: %w", err)
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", fmt.Errorf("factschema module dir is empty")
	}
	return filepath.Join(dir, "schema"), nil
}

func requiredPayloadKeys(schemaRoot, schemaRef string) ([]string, error) {
	schemaRef = strings.TrimSpace(schemaRef)
	if schemaRef == "" {
		return []string{}, nil
	}
	base := filepath.Base(schemaRef)
	raw, err := os.ReadFile(filepath.Join(schemaRoot, base)) // #nosec G304 -- reads the pinned factschema module schema named by the registry shard
	if err != nil {
		return nil, fmt.Errorf("read payload schema %s: %w", base, err)
	}
	var schema payloadSchema
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("decode payload schema %s: %w", base, err)
	}
	keys := append([]string(nil), schema.Required...)
	sort.Strings(keys)
	return keys, nil
}

func collectorKindFromProducer(producer string) string {
	name := strings.TrimPrefix(producer, "collector-")
	switch name {
	case "aws-cloud":
		return "aws"
	case "azure-cloud":
		return "azure"
	case "gcp-cloud":
		return "gcp"
	default:
		return strings.ReplaceAll(name, "-", "_")
	}
}

func renderContractYAML(spec *contractSpec) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# Generated from specs/fact-kind-registry.v1.yaml and its generated shards.\n")
	buf.WriteString("# DO NOT EDIT. Required payload keys come from the pinned factschema JSON Schema required arrays.\n")
	buf.WriteString("# Version: 1.0.0\n")
	buf.WriteString("# Owner:   specs/fact-kind-registry.v1.yaml\n\n")
	buf.WriteString("version: \"1.0.0\"\n\n")
	buf.WriteString("collectors:\n")
	collectorNames := make([]string, 0, len(spec.Collectors))
	for name := range spec.Collectors {
		collectorNames = append(collectorNames, name)
	}
	sort.Strings(collectorNames)
	for _, name := range collectorNames {
		col := spec.Collectors[name]
		fmt.Fprintf(&buf, "  %s:\n", name)
		fmt.Fprintf(&buf, "    collector_kind: %s\n", col.CollectorKind)
		buf.WriteString("    fact_kinds:\n")
		kindNames := make([]string, 0, len(col.FactKinds))
		for kind := range col.FactKinds {
			kindNames = append(kindNames, kind)
		}
		sort.Strings(kindNames)
		for _, kind := range kindNames {
			fmt.Fprintf(&buf, "      %s:\n", kind)
			keys := col.FactKinds[kind].RequiredPayloadKeys
			if len(keys) == 0 {
				buf.WriteString("        required_payload_keys: []\n")
				continue
			}
			buf.WriteString("        required_payload_keys:\n")
			for _, key := range keys {
				fmt.Fprintf(&buf, "          - %s\n", key)
			}
		}
		buf.WriteString("\n")
	}
	return append(bytes.TrimRight(buf.Bytes(), "\n"), '\n'), nil
}
