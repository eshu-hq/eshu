// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"strconv"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func tfModuleEntityFact(id, name string, line int, metadata map[string]any) facts.Envelope {
	payload := map[string]any{
		"entity_type": "TerraformModule", "entity_name": name,
		"relative_path": "environments/qa/main.tf", "repo_id": "repo-1",
		"start_line": line, "end_line": line,
	}
	if metadata != nil {
		payload["entity_metadata"] = metadata
	}
	return facts.Envelope{FactID: id, FactKind: "content_entity", Payload: payload}
}

func TestExtractEntityRowsTerraformModuleSourceEnrichment(t *testing.T) {
	t.Parallel()
	fileFact := facts.Envelope{
		FactID: "file-1", FactKind: "file",
		Payload: map[string]any{
			"relative_path": "environments/qa/main.tf",
			"parsed_file_data": map[string]any{
				"terraform_modules": []any{
					map[string]any{"name": "sqs", "source": "registry.example.com/org/sqs-queue/aws", "line_number": 1},
					map[string]any{"name": "vpc", "source": "registry.example.com/org/vpc/aws", "line_number": 10},
					map[string]any{"name": "dup", "source": "registry.example.com/org/a/aws", "line_number": 20},
					map[string]any{"name": "dup", "source": "registry.example.com/org/b/aws", "line_number": 30},
				},
			},
		},
	}
	envelopes := []facts.Envelope{
		fileFact,
		tfModuleEntityFact("e1", "sqs", 1, map[string]any{"version": "1.0"}),
		tfModuleEntityFact("e2", "vpc", 10, nil),
		tfModuleEntityFact("e3", "dup", 30, nil),
		tfModuleEntityFact("e4", "sqs", 1, map[string]any{"source": "registry.example.com/org/explicit/aws"}),
		// Wrong line for dup: no exact match and name is not unique in file.
		tfModuleEntityFact("e5", "dup", 99, nil),
		// Wrong line for vpc: unique-in-file fallback supplies it.
		tfModuleEntityFact("e6", "vpc", 99, nil),
	}
	rows := ExtractEntityRows(envelopes, "repo-1", "/workspace/org/infra-stack")
	byKey := map[string]EntityRow{}
	for _, row := range rows {
		if row.Label != "TerraformModule" {
			t.Fatalf("unexpected label row %+v", row)
		}
		byKey[row.EntityName+"/"+strconv.Itoa(row.StartLine)] = row
	}
	checks := map[string]string{
		"sqs/1":  "registry.example.com/org/explicit/aws", // e4 dedup replaces e1? see below
		"vpc/10": "registry.example.com/org/vpc/aws",
		"dup/30": "registry.example.com/org/b/aws",
		"vpc/99": "registry.example.com/org/vpc/aws",
	}
	// e1 and e4 share dedup key (same name+line); last wins in extractEntities.
	// That proves explicit source is never overwritten for that row.
	for key, want := range checks {
		row, ok := byKey[key]
		if !ok {
			t.Fatalf("missing row %q in %+v", key, rows)
		}
		if got, _ := row.Metadata["source"].(string); got != want {
			t.Fatalf("row %s Metadata[source] = %#v, want %q", key, row.Metadata["source"], want)
		}
	}
	if row, ok := byKey["dup/99"]; ok {
		if got, _ := row.Metadata["source"].(string); got != "" {
			t.Fatalf("dup/99 must not guess between duplicate declarations, got %q", got)
		}
	}
	// Standalone legacy row without explicit metadata gets enriched.
	rows2 := ExtractEntityRows([]facts.Envelope{fileFact, tfModuleEntityFact("e1", "sqs", 1, map[string]any{"version": "1.0"})}, "repo-1", "/workspace/org/infra-stack")
	if len(rows2) != 1 {
		t.Fatalf("rows2 = %+v, want 1", rows2)
	}
	if got, _ := rows2[0].Metadata["source"].(string); got != "registry.example.com/org/sqs-queue/aws" {
		t.Fatalf("legacy sqs source = %#v, want registry source", rows2[0].Metadata["source"])
	}
	if got, _ := rows2[0].Metadata["version"].(string); got != "1.0" {
		t.Fatalf("version metadata lost: %#v", rows2[0].Metadata)
	}
	// Entries with an empty name or empty source never enter the maps:
	// an empty-source duplicate must not poison the unique fallback.
	exact, unique := terraformModuleSources([]facts.Envelope{{
		FactID: "file-2", FactKind: "file",
		Payload: map[string]any{
			"relative_path": "main.tf",
			"parsed_file_data": map[string]any{
				"terraform_modules": []any{
					map[string]any{"name": "", "source": "registry.example.com/org/unnamed/aws", "line_number": 1},
					map[string]any{"name": "ghost", "source": "", "line_number": 2},
					map[string]any{"name": "ghost", "source": "registry.example.com/org/ghost/aws", "line_number": 3},
				},
			},
		},
	}})
	if len(exact) != 1 {
		t.Fatalf("exact = %v, want only the named+ sourced ghost entry", exact)
	}
	if got := unique[tfModuleNameKey{rel: "main.tf", name: "ghost"}]; got != "registry.example.com/org/ghost/aws" {
		t.Fatalf("unique ghost = %q, want real source (empty-source entry must be skipped)", got)
	}
	if _, ok := unique[tfModuleNameKey{rel: "main.tf", name: ""}]; ok {
		t.Fatalf("unnamed module entered unique map: %v", unique)
	}
	// A tombstoned file fact must not supply sources.
	tombstoned := fileFact
	tombstoned.IsTombstone = true
	rows3 := ExtractEntityRows([]facts.Envelope{tombstoned, tfModuleEntityFact("e1", "sqs", 1, nil)}, "repo-1", "/workspace/org/infra-stack")
	if len(rows3) != 1 {
		t.Fatalf("rows3 = %+v, want 1", rows3)
	}
	if got, _ := rows3[0].Metadata["source"].(string); got != "" {
		t.Fatalf("tombstoned file supplied source %q, want empty", got)
	}
	// Entries without a positive line number must not populate the exact map
	// so ambiguous line-less duplicates cannot last-write-win at line 0.
	exactNoLine, uniqueNoLine := terraformModuleSources([]facts.Envelope{{
		FactID: "file-3", FactKind: "file",
		Payload: map[string]any{
			"relative_path": "main.tf",
			"parsed_file_data": map[string]any{
				"terraform_modules": []any{
					map[string]any{"name": "dup", "source": "registry.example.com/org/a/aws"},
					map[string]any{"name": "dup", "source": "registry.example.com/org/b/aws"},
				},
			},
		},
	}})
	if len(exactNoLine) != 0 || len(uniqueNoLine) != 0 {
		t.Fatalf("line-less duplicates entered maps: exact=%v unique=%v", exactNoLine, uniqueNoLine)
	}
}
