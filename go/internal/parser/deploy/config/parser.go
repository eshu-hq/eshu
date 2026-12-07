// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

// Parse reads path (failing safe if > MaxBytesPerFile or unreadable) and
// extracts non-secret structural metadata into payload["variables"].
func Parse(filePath string, isDependency bool) (map[string]any, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("stat deploy_config file: %w", err)
	}
	if info.Size() > MaxBytesPerFile {
		payload := shared.BasePayload(filePath, "deploy_config", isDependency)
		payload["variables"] = []map[string]any{}
		return payload, nil
	}

	source, err := shared.ReadSource(filePath)
	if err != nil {
		return nil, fmt.Errorf("read deploy_config file: %w", err)
	}
	return ParseBytes(filePath, source, isDependency)
}

// ParseBytes extracts strictly non-secret deployment config metadata from src.
// Malformed XML or inputs exceeding MaxBytesPerFile fail safe with empty
// variables and zero raw-source fallback.
func ParseBytes(filePath string, src []byte, isDependency bool) (map[string]any, error) {
	payload := shared.BasePayload(filePath, "deploy_config", isDependency)
	payload["variables"] = []map[string]any{}

	if len(src) > MaxBytesPerFile {
		return payload, nil
	}

	base := strings.ToLower(path.Base(strings.ReplaceAll(filePath, "\\", "/")))
	sourceFormat, isXML := detectSourceFormat(base)
	if sourceFormat == "" {
		return payload, nil
	}

	workSrc := src
	var inlineRefs []j2InlineRef
	if sourceFormat == SourceFormatJinja2XML || sourceFormat == SourceFormatJinja2Properties {
		workSrc, inlineRefs = preprocessJinja(src)
	}

	var records []variableRecord
	var ok bool
	if isXML {
		records, ok = parseXMLDocument(filePath, workSrc, sourceFormat)
	} else {
		records, ok = parsePropertiesDocument(workSrc, sourceFormat)
	}
	if !ok {
		return payload, nil
	}

	records = mergeUnattributedJinjaRefs(records, inlineRefs, sourceFormat)
	payload["variables"] = toVariableRows(records)
	return payload, nil
}

func detectSourceFormat(base string) (format string, isXML bool) {
	switch {
	case strings.HasSuffix(base, ".xml.j2") || strings.HasSuffix(base, ".xml.jinja") || strings.HasSuffix(base, ".xml.jinja2"):
		return SourceFormatJinja2XML, true
	case strings.HasSuffix(base, ".properties.j2") || strings.HasSuffix(base, ".properties.jinja") || strings.HasSuffix(base, ".properties.jinja2"):
		return SourceFormatJinja2Properties, false
	case strings.HasSuffix(base, ".xml"):
		return SourceFormatXML, true
	case strings.HasSuffix(base, ".properties"):
		return SourceFormatProperties, false
	default:
		return "", false
	}
}

func mergeUnattributedJinjaRefs(records []variableRecord, refs []j2InlineRef, sourceFormat string) []variableRecord {
	if len(refs) == 0 {
		return records
	}
	seen := make(map[string]struct{}, len(records))
	for _, rec := range records {
		if rec.configKind != ConfigKindSecretReference {
			continue
		}
		k1 := fmt.Sprintf("%d\x00%s\x00%s", rec.line, rec.provider, rec.keyName)
		k2 := fmt.Sprintf("%d\x00%s\x00%s", rec.line, rec.provider, rec.refPath)
		seen[k1] = struct{}{}
		seen[k2] = struct{}{}
	}
	for _, ref := range refs {
		k1 := fmt.Sprintf("%d\x00%s\x00%s", ref.line, ref.provider, ref.keyName)
		k2 := fmt.Sprintf("%d\x00%s\x00%s", ref.line, ref.provider, ref.refPath)
		if _, ok := seen[k1]; ok {
			continue
		}
		if _, ok := seen[k2]; ok {
			continue
		}
		records = append(records, variableRecord{
			line:         ref.line,
			configKind:   ConfigKindSecretReference,
			sourceFormat: sourceFormat,
			provider:     ref.provider,
			keyName:      ref.keyName,
			refPath:      ref.refPath,
		})
	}
	return records
}
