// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/decode"
)

type tfModuleSourceKey struct {
	rel  string
	name string
	line int
}

type tfModuleNameKey struct {
	rel  string
	name string
}

// enrichTerraformModuleSources fills Metadata["source"] on TerraformModule
// rows from the same batch's file facts when the content_entity fact
// (legacy generations) lacks it. Exact (file, name, line) matches win;
// the (file, name) fallback applies only when that name is declared once
// in that file, so duplicate declarations never guess. Rows with an
// explicit non-empty source are never overwritten, and EntityIDs are
// untouched.
func enrichTerraformModuleSources(rows []EntityRow, envelopes []facts.Envelope) {
	// Sources load lazily on the first row that can use them, so batches
	// without a source-less TerraformModule pay no file-fact scan.
	var exact map[tfModuleSourceKey]string
	var unique map[tfModuleNameKey]string
	for i := range rows {
		if rows[i].Label != "TerraformModule" {
			continue
		}
		if src, _ := rows[i].Metadata["source"].(string); strings.TrimSpace(src) != "" {
			continue
		}
		if exact == nil {
			exact, unique = terraformModuleSources(envelopes)
		}
		rel := cleanRelativePath(rows[i].RelativePath)
		name := strings.TrimSpace(rows[i].EntityName)
		src := exact[tfModuleSourceKey{rel: rel, name: name, line: rows[i].StartLine}]
		if src == "" {
			src = unique[tfModuleNameKey{rel: rel, name: name}]
		}
		if src == "" {
			continue
		}
		if rows[i].Metadata == nil {
			rows[i].Metadata = make(map[string]any, 1)
		} else {
			rows[i].Metadata = cloneAnyMap(rows[i].Metadata)
		}
		rows[i].Metadata["source"] = src
	}
}

func terraformModuleSources(envelopes []facts.Envelope) (map[tfModuleSourceKey]string, map[tfModuleNameKey]string) {
	exact := map[tfModuleSourceKey]string{}
	counts := map[tfModuleNameKey]int{}
	unique := map[tfModuleNameKey]string{}
	for _, env := range decode.FilterFileFacts(envelopes) {
		if env.IsTombstone {
			continue
		}
		rel, _ := decode.PayloadString(env.Payload, "relative_path")
		if rel == "" {
			rel, _ = decode.PayloadString(env.Payload, "path")
		}
		rel = cleanRelativePath(rel)
		if rel == "" {
			continue
		}
		for _, mod := range terraformModulesBucket(env.Payload) {
			name, _ := decode.PayloadString(mod, "name")
			src, _ := decode.PayloadString(mod, "source")
			if name == "" || src == "" {
				continue
			}
			line, ok := decode.PayloadInt(mod, "line_number")
			if !ok {
				line, _ = decode.PayloadInt(mod, "start_line")
			}
			if line > 0 {
				exact[tfModuleSourceKey{rel: rel, name: name, line: line}] = src
			}
			key := tfModuleNameKey{rel: rel, name: name}
			counts[key]++
			unique[key] = src
		}
	}
	for key, count := range counts {
		if count != 1 {
			delete(unique, key)
		}
	}
	return exact, unique
}

func terraformModulesBucket(payload map[string]any) []map[string]any {
	parsed, ok := payload["parsed_file_data"].(map[string]any)
	if !ok {
		return nil
	}
	switch bucket := parsed["terraform_modules"].(type) {
	case []map[string]any:
		return bucket
	case []any:
		out := make([]map[string]any, 0, len(bucket))
		for _, entry := range bucket {
			if item, ok := entry.(map[string]any); ok {
				out = append(out, item)
			}
		}
		return out
	default:
		return nil
	}
}

func cleanRelativePath(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if trimmed == "" {
		return ""
	}
	cleaned := strings.TrimPrefix(path.Clean(trimmed), "./")
	if cleaned == "." {
		return ""
	}
	return cleaned
}
