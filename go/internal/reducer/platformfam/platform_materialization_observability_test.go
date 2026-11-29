// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package platformfam

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestPlatformMaterializationHandlerLogsStageTiming(t *testing.T) {
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	handler := PlatformMaterializationHandler{
		Writer: &recordingPlatformMaterializationWriter{
			result: PlatformMaterializationWriteResult{
				CanonicalWrites: 1,
				EvidenceSummary: "materialized platform binding",
			},
		},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:        "intent-pm-observe",
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainDeploymentMapping,
		Cause:           "platform discovered",
		EntityKeys:      []string{"platform:kubernetes:aws:prod-cluster", "repo:service-edge-api"},
		RelatedScopeIDs: []string{"scope-1"},
		EnqueuedAt:      time.Date(2026, time.April, 28, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 28, 12, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusClaimed,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	logText := logs.String()
	for _, want := range []string{
		`"msg":"deployment mapping materialization completed"`,
		`"entity_key_count":2`,
		`"related_scope_count":1`,
		`"canonical_write_count":1`,
		`"platform_write_duration_seconds":`,
		`"cross_repo_resolution_duration_seconds":`,
		`"workload_replay_duration_seconds":`,
		`"phase_publish_duration_seconds":`,
		`"total_duration_seconds":`,
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("logs missing %s:\n%s", want, logText)
		}
	}
}
