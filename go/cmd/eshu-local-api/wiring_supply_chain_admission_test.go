// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	vulnerabilitysuppressionv1 "github.com/eshu-hq/eshu-sdk/factschema/vulnerabilitysuppression/v1"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// fakeSuppressionAdmission is a no-store admission port: the supply-chain
// handler test below proves the handler carries the injected versioned
// admission contract without opening a direct table handle.
type fakeSuppressionAdmission struct {
	admitted impact.VulnerabilitySuppressionMutationResult
}

func (f *fakeSuppressionAdmission) UpsertVulnerabilitySuppression(
	_ context.Context,
	_ vulnerabilitysuppressionv1.Suppression,
) (impact.VulnerabilitySuppressionMutationResult, error) {
	return f.admitted, nil
}

// TestNewSupplyChainHandlerTakesAdmissionContract proves the #8872 seam: the
// supply-chain handler is built with the versioned suppression admission
// contract, not a *sql.DB writer handle. The handler must carry the exact
// injected port (identity, not merely non-nil) so eshu-api can later bind a
// core-issued admission endpoint.
func TestNewSupplyChainHandlerTakesAdmissionContract(t *testing.T) {
	t.Parallel()

	admission := &fakeSuppressionAdmission{}
	handler := newSupplyChainHandler(admission, nil, nil, nil, query.QueryProfile(""), false, nil, nil)
	if handler == nil {
		t.Fatal("newSupplyChainHandler() = nil, want a handler bound to the admission contract")
	}
	if handler.SuppressionMutations != query.SuppressionAdmission(admission) {
		t.Fatalf("handler.SuppressionMutations = %T(%v), want the exact injected admission contract %T(%v)", handler.SuppressionMutations, handler.SuppressionMutations, admission, admission)
	}
}

// TestNewSupplyChainHandlerRoutesExplanationsThroughWinnersReadModel proves
// the #11535 explain miss and #12095 advisory-evidence miss: the findings list
// served the maintained winners table while the explanation and advisory
// evidence stores stayed on the legacy fact read, which the C2 write stop leaves
// unmaintained (empty on new generations, stale until retention removes
// pre-write-stop rows). The handler must carry the winners read-model flag to
// findings, explanations, and advisory evidence identically.
func TestNewSupplyChainHandlerRoutesExplanationsThroughWinnersReadModel(t *testing.T) {
	t.Parallel()

	for _, want := range []bool{true, false} {
		handler := newSupplyChainHandler(&fakeSuppressionAdmission{}, nil, nil, nil, query.QueryProfile(""), want, nil, nil)
		if handler == nil {
			t.Fatalf("newSupplyChainHandler(winners=%v) = nil", want)
		}
		findings, ok := handler.ImpactFindings.(impact.PostgresFindingStore)
		if !ok {
			t.Fatalf("handler.ImpactFindings = %T, want impact.PostgresFindingStore", handler.ImpactFindings)
		}
		if findings.ReadFromWinners != want {
			t.Fatalf("handler.ImpactFindings.ReadFromWinners = %v, want %v", findings.ReadFromWinners, want)
		}
		explanations, ok := handler.ImpactExplanations.(impact.PostgresFindingStore)
		if !ok {
			t.Fatalf("handler.ImpactExplanations = %T, want impact.PostgresFindingStore", handler.ImpactExplanations)
		}
		if explanations.ReadFromWinners != want {
			t.Fatalf("handler.ImpactExplanations.ReadFromWinners = %v, want %v", explanations.ReadFromWinners, want)
		}
		evidence, ok := handler.AdvisoryEvidence.(advisory.PostgresEvidenceStore)
		if !ok {
			t.Fatalf("handler.AdvisoryEvidence = %T, want advisory.PostgresEvidenceStore", handler.AdvisoryEvidence)
		}
		if evidence.ReadFromWinners != want {
			t.Fatalf("handler.AdvisoryEvidence.ReadFromWinners = %v, want %v", evidence.ReadFromWinners, want)
		}
	}
}

func TestResolveSupplyChainImpactWinnersReadStartupWarn(t *testing.T) {
	t.Parallel()

	longBogus := strings.Repeat("not-a-bool-", 20)
	for _, tc := range []struct {
		name       string
		env        string
		want       bool
		wantWarns  int
		wantReason string
	}{
		{name: "default unset", env: "", want: true, wantWarns: 0},
		{name: "whitespace unset", env: "   ", want: true, wantWarns: 0},
		{name: "explicit true", env: "true", want: true, wantWarns: 0},
		{name: "explicit 1", env: "1", want: true, wantWarns: 0},
		{name: "explicit false", env: "false", want: false, wantWarns: 1, wantReason: "explicit_false"},
		{name: "explicit 0", env: "0", want: false, wantWarns: 1, wantReason: "explicit_false"},
		{name: "invalid non-empty", env: longBogus, want: false, wantWarns: 1, wantReason: "invalid_bool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			getenv := func(key string) string {
				if key == query.SupplyChainImpactWinnersReadEnv {
					return tc.env
				}
				return ""
			}
			got := resolveSupplyChainImpactWinnersRead(getenv, logger)
			if got != tc.want {
				t.Fatalf("resolveSupplyChainImpactWinnersRead(%q) = %v, want %v", tc.env, got, tc.want)
			}
			logs := buf.String()
			warnCount := strings.Count(logs, "level=WARN")
			if warnCount != tc.wantWarns {
				t.Fatalf("warn count = %d, want %d; logs=%q", warnCount, tc.wantWarns, logs)
			}
			if tc.wantReason != "" {
				if !strings.Contains(logs, "reason="+tc.wantReason) {
					t.Fatalf("logs missing reason=%s: %q", tc.wantReason, logs)
				}
				if !strings.Contains(logs, "unmaintained after the PR-C2 write stop") ||
					!strings.Contains(logs, "stale pre-write-stop rows until retention removes them") {
					t.Fatalf("logs missing retention-accurate PR-C2 wording: %q", logs)
				}
			}
			if tc.env == longBogus && strings.Contains(logs, longBogus) {
				t.Fatalf("logs leaked raw unbounded env value: %q", logs)
			}
		})
	}

	t.Run("nil logger and nil getenv are safe", func(t *testing.T) {
		t.Parallel()
		if got := resolveSupplyChainImpactWinnersRead(func(string) string { return "false" }, nil); got {
			t.Fatal("nil logger with false = true, want false")
		}
		if got := resolveSupplyChainImpactWinnersRead(nil, nil); !got {
			t.Fatal("nil getenv and nil logger = false, want true")
		}
	})
}
