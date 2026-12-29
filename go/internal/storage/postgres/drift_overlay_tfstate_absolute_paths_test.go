// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestTerraformDriftOverlayLoadDriftConfigAbsoluteParserPaths(t *testing.T) {
	t.Parallel()
	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	const scopeID = "repository:org/infra-stack"
	qaModules := []byte(`[{"name":"sqs","source":"registry.example.com/org/sqs-queue/aws","path":"/workspace/org/infra-stack/environments/qa/main.tf","uid":"mod-qa-sqs","line_number":10}]`)
	devModules := []byte(`[{"name":"sqs","source":"registry.example.com/org/sqs-queue/aws","path":"/workspace/org/infra-stack/environments/dev/main.tf","uid":"mod-dev-sqs","line_number":10}]`)
	qaResources := []byte(`[{"name":"aws_sqs_queue.this","resource_type":"aws_sqs_queue","resource_name":"this","path":"/workspace/org/infra-stack/environments/qa/main.tf","lang":"hcl","line_number":1}]`)
	// This entry carries its own relative_path (qa) while its file row
	// below claims dev: the entry value must win and never be overwritten.
	otherResources := []byte(`[{"name":"aws_sqs_queue.other","resource_type":"aws_sqs_queue","resource_name":"other","path":"/workspace/org/infra-stack/environments/qa/other.tf","relative_path":"environments/qa/other.tf","lang":"hcl","line_number":1}]`)
	payloadRow := func(factID, rel string, payload []byte) []any {
		return []any{factID, scopeID, "gen-1", "file:" + rel, false, rel, payload, observed}
	}
	fake := &fakeExecQueryer{queryResponses: []queueFakeRows{
		// 1. anchor check
		{rows: [][]any{{sql.NullString{String: "gen-1", Valid: true}}}},
		// 2. module calls active
		{rows: [][]any{
			payloadRow("f-qa-mod", "environments/qa/main.tf", qaModules),
			payloadRow("f-dev-mod", "environments/dev/main.tf", devModules),
		}},
		// 3. delta targets (empty)
		{},
		// 4. config resources active
		{rows: [][]any{
			payloadRow("f-qa-res", "environments/qa/main.tf", qaResources),
			payloadRow("f-other-res", "environments/dev/main.tf", otherResources),
		}},
	}}
	overlay := TerraformDriftOverlay{Store: NewFactStore(fake)}
	overlaid, err := overlay.LoadDriftConfig(context.Background(), scopeID, "gen-1")
	if err != nil {
		t.Fatalf("LoadDriftConfig: %v (queries=%d)", err, len(fake.queries))
	}
	calls, err := overlaid.ExternalModulesForStack(context.Background(), "org/infra-stack", "environments/qa/backend.tf")
	if err != nil {
		t.Fatalf("ExternalModulesForStack: %v", err)
	}
	if len(calls) != 1 || calls[0].Ambiguous || calls[0].ModuleUID != "mod-qa-sqs" {
		t.Fatalf("calls = %+v, want single unique mod-qa-sqs", calls)
	}
	bundleCalls := overlaid.ModuleCallEntries().ExternalModulesForStack(context.Background(), "org/infra-stack", "environments/qa/backend.tf")
	if len(bundleCalls) != 1 || bundleCalls[0].ModuleUID != "mod-qa-sqs" {
		t.Fatalf("bundle calls = %+v, want single mod-qa-sqs", bundleCalls)
	}
	if overlaid.ConfigByAddress()["aws_sqs_queue.this"] == nil {
		t.Fatalf("config missing aws_sqs_queue.this: %+v", overlaid.ConfigByAddress())
	}
	// Resource entries must carry the file relative_path so subdir scoping
	// works against absolute parser paths through the production overlay.
	subdirCfg, err := overlaid.ConfigByAddressForSubdir(context.Background(), "environments/qa")
	if err != nil {
		t.Fatalf("ConfigByAddressForSubdir: %v", err)
	}
	if subdirCfg["aws_sqs_queue.this"] == nil {
		t.Fatalf("subdir config missing aws_sqs_queue.this: %+v", subdirCfg)
	}
	if subdirCfg["aws_sqs_queue.other"] == nil {
		t.Fatalf("entry relative_path was overwritten by file row relative_path: %v", subdirCfg)
	}
	if len(fake.queries) != 4 {
		t.Fatalf("queries = %d, want 4 (anchor+modules+targets+config)", len(fake.queries))
	}
}
