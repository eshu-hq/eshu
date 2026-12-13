// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TerraformRemoteStateLoader loads the canonical terraform_remote_state index:
// every remote-state read in the active git corpus plus every canonical owner
// of the state keys those reads name (issue #12701). The root seam wires
// tfstate.PostgresTerraformBackendQuery.LoadTerraformRemoteStateIndex.
type TerraformRemoteStateLoader func(ctx context.Context) (relationships.TerraformRemoteStateIndex, error)

// ErrTerraformRemoteStateLoaderRequired reports a Store built without its
// TerraformRemoteStateLoader. Both maintenance passes refuse to run without
// it: a pass that skipped the step would publish backward-evidence readiness
// over a partial result and silently drop every remote-state edge.
var ErrTerraformRemoteStateLoaderRequired = errors.New("terraform remote-state loader is required")

// Bounded direction labels for eshu_dp_terraform_remote_state_resolution_total.
const (
	remoteStateDirectionForward = "forward"
	remoteStateDirectionReverse = "reverse"
)

// LoadTerraformRemoteStateIndex runs the store's remote-state loader once.
// Callers load it at most once per pass and reuse it for both directions.
func (s Store) LoadTerraformRemoteStateIndex(ctx context.Context) (relationships.TerraformRemoteStateIndex, error) {
	if s.LoadTerraformRemoteState == nil {
		return relationships.TerraformRemoteStateIndex{}, ErrTerraformRemoteStateLoaderRequired
	}
	index, err := s.LoadTerraformRemoteState(ctx)
	if err != nil {
		return relationships.TerraformRemoteStateIndex{}, fmt.Errorf("load terraform remote-state index: %w", err)
	}
	return index, nil
}

// RecordTerraformRemoteStateResolution emits the resolution tallies on
// eshu_dp_terraform_remote_state_resolution_total and the active span, and
// one deferred_backfill_terraform_remote_state log line naming the pass. A
// nil Instruments records no metric.
func RecordTerraformRemoteStateResolution(
	ctx context.Context,
	instruments *telemetry.Instruments,
	pass string,
	reads int,
	resolution relationships.TerraformRemoteStateResolution,
) {
	if instruments != nil && instruments.TerraformRemoteStateResolution != nil {
		counter := instruments.TerraformRemoteStateResolution
		for direction, stats := range map[string]relationships.TerraformRemoteStateResolutionStats{
			remoteStateDirectionForward: resolution.Forward,
			remoteStateDirectionReverse: resolution.Reverse,
		} {
			for outcome, count := range map[string]int{
				"linked": stats.Linked, "ambiguous": stats.Ambiguous, "unresolved": stats.Unresolved,
			} {
				if count > 0 {
					counter.Add(ctx, int64(count), metric.WithAttributes(
						telemetry.AttrDirection(direction), telemetry.AttrOutcome(outcome)))
				}
			}
		}
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("terraform_remote_state_reads", reads),
		attribute.Int("terraform_remote_state_evidence", len(resolution.Evidence)),
	)
	log.Printf(
		"deferred_backfill_terraform_remote_state pass=%s reads=%d evidence=%d forward_linked=%d forward_ambiguous=%d forward_unresolved=%d reverse_linked=%d reverse_ambiguous=%d reverse_unresolved=%d",
		pass, reads, len(resolution.Evidence),
		resolution.Forward.Linked, resolution.Forward.Ambiguous, resolution.Forward.Unresolved,
		resolution.Reverse.Linked, resolution.Reverse.Ambiguous, resolution.Reverse.Unresolved,
	)
}

// appendTerraformRemoteStateEvidence is the whole pass's remote-state step:
// it resolves every read in the corpus (all forward, since every partition is
// in the pass) and adds the evidence to evidenceBySourceRepo, so it flows
// through the same batch writer, readiness fan-in, and reopen as discovered
// evidence. It does not depend on the memo: a memo-hit partition that gains
// a row is un-skipped by ExcludePartitionsWithNewEvidence. It returns the
// number of evidence facts added.
func (s Store) appendTerraformRemoteStateEvidence(
	ctx context.Context,
	evidenceBySourceRepo map[string][]relationships.EvidenceFact,
	instruments *telemetry.Instruments,
) (int64, error) {
	index, err := s.LoadTerraformRemoteStateIndex(ctx)
	if err != nil {
		return 0, err
	}
	resolution := relationships.ResolveTerraformRemoteStateEvidence(index, nil)
	RecordTerraformRemoteStateResolution(ctx, instruments, "whole", len(index.Reads), resolution)
	var added int64
	for _, fact := range resolution.Evidence {
		if strings.TrimSpace(fact.SourceRepoID) == "" || strings.TrimSpace(fact.TargetRepoID) == "" {
			continue
		}
		evidenceBySourceRepo[fact.SourceRepoID] = append(evidenceBySourceRepo[fact.SourceRepoID], fact)
		added++
	}
	return added, nil
}
