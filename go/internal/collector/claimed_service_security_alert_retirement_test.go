// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestSettleClaimedCommitLogsSecurityAlertRetirementUnchangedSkip proves that
// replaying an already-retired security-alert scope logs a structured
// unchanged-skip event when IngestionStore marks CommitDispositionUnchangedSkip.
func TestSettleClaimedCommitLogsSecurityAlertRetirementUnchangedSkip(t *testing.T) {
	logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	const scopeID = "security-alert:github:acme/retired"
	service := ClaimedService{CollectorKind: scope.CollectorSecurityAlert}
	item := workflow.WorkItem{
		CollectorKind:       scope.CollectorSecurityAlert,
		CollectorInstanceID: "inst-1",
		ScopeID:             scopeID,
		AcceptanceUnitID:    shard.RetirementAcceptanceUnitID(scopeID),
		GenerationID:        "gen-r2",
	}

	ctx, box := WithCommitDisposition(context.Background())
	MarkCommitUnchangedSkip(ctx)
	service.settleClaimedCommit(ctx, item, CollectedGeneration{}, box)

	if !strings.Contains(logs.String(), "security_alert.scope_retirement_unchanged_skipped") {
		t.Fatalf("logs missing security_alert.scope_retirement_unchanged_skipped: %s", logs.String())
	}

	// Negative control: normal collection unchanged skip does not emit the retirement skip log.
	logs.Reset()
	nonRetire := item
	nonRetire.AcceptanceUnitID = scopeID
	service.settleClaimedCommit(ctx, nonRetire, CollectedGeneration{}, box)
	if strings.Contains(logs.String(), "security_alert.scope_retirement_unchanged_skipped") {
		t.Fatalf("unexpected retirement skip log for normal collection: %s", logs.String())
	}
}
