// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/model"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

func unresolvedLocalBackendFileData() []map[string]any {
	backend := map[string]any{
		"backend_kind":          "local",
		"name":                  "local",
		"path":                  "/repos/platform-infra/main.tf",
		"state_path":            "${terraform.workspace}.tfstate",
		"state_path_is_literal": false,
	}
	return []map[string]any{
		{"terraform_backends": []map[string]any{backend}},
	}
}

func TestTerraformStateBackendExpressionWarningFactCountUsesCoreEvaluator(t *testing.T) {
	t.Parallel()

	if got, want := TerraformStateBackendExpressionWarningFactCount(
		"platform-infra", unresolvedLocalBackendFileData(),
	), 1; got != want {
		t.Fatalf("TerraformStateBackendExpressionWarningFactCount() = %d, want %d", got, want)
	}
	if got := TerraformStateBackendExpressionWarningFactCount("platform-infra", nil); got != 0 {
		t.Fatalf("TerraformStateBackendExpressionWarningFactCount(no backends) = %d, want 0", got)
	}
}

func TestEmitTerraformStateBackendExpressionWarningsEmitsClassifiedEnvelope(t *testing.T) {
	t.Parallel()

	ch := make(chan facts.Envelope, 1)
	var count atomic.Int64
	writer := model.NewFactStreamWriter(ch, &count, "test")
	observedAt := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)

	EmitTerraformStateBackendExpressionWarnings(
		writer, "platform-infra", "scope-1", "gen-1", observedAt, unresolvedLocalBackendFileData(),
	)

	select {
	case got := <-ch:
		if got.FactKind != cloud.TerraformStateWarningFactKind {
			t.Fatalf("FactKind = %q, want %q", got.FactKind, cloud.TerraformStateWarningFactKind)
		}
		if got.Payload["warning_kind"] != coretfstate.BackendWarningKindUnresolvedExpression {
			t.Fatalf("warning_kind = %#v, want %q", got.Payload["warning_kind"], coretfstate.BackendWarningKindUnresolvedExpression)
		}
		if got.Payload["backend_kind"] != "local" {
			t.Fatalf("backend_kind = %#v, want local", got.Payload["backend_kind"])
		}
	default:
		t.Fatal("EmitTerraformStateBackendExpressionWarnings() sent no envelope, want one classified warning")
	}
	if count.Load() != 1 {
		t.Fatalf("writer count = %d, want 1", count.Load())
	}
}
