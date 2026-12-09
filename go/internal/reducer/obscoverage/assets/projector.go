// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Writer persists one committed scope generation of observability assets.
// *pgobs.Store implements it.
type Writer interface {
	ReplaceScopeGeneration(ctx context.Context, write pgobs.GenerationWrite) (pgobs.WriteResult, error)
}

// Request describes one scope generation to project into observability_assets_current.
type Request struct {
	ScopeID           string
	GenerationID      string
	ReconcileComplete bool
	Envelopes         []facts.Envelope
}

// Result reports one observability asset projection run.
type Result struct {
	pgobs.WriteResult
	Built            int
	Complete         bool
	BlockingWarnings int
	Quarantined      []factdecode.QuarantinedFact
}

// Projector decodes observability.* facts and writes observability_assets_current.
type Projector struct {
	Writer      Writer
	Instruments *telemetry.Instruments
}

// NewProjector builds a Projector over writer.
func NewProjector(writer Writer, instruments *telemetry.Instruments) *Projector {
	return &Projector{Writer: writer, Instruments: instruments}
}

// FactKinds returns the ordered observability fact kinds projected by this package.
func FactKinds() []string {
	return facts.ObservabilityFactKinds()
}

// Project decodes the generation's observability facts, quarantines malformed
// payloads, evaluates completeness, and persists the generation transactionally.
func (p *Projector) Project(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.Writer == nil {
		return Result{}, fmt.Errorf("observability assets projector writer is required")
	}
	start := time.Now()
	var (
		assets      []pgobs.Asset
		deletions   []pgobs.Deletion
		quarantined []factdecode.QuarantinedFact
		blocking    int
		maxToken    int64
		hasToken    bool
		minObserved time.Time
	)

	for _, env := range req.Envelopes {
		if _, ok := facts.ObservabilitySchemaVersion(env.FactKind); !ok {
			continue
		}
		if !hasToken || env.FencingToken > maxToken {
			maxToken = env.FencingToken
		}
		hasToken = true
		if !env.ObservedAt.IsZero() && (minObserved.IsZero() || env.ObservedAt.Before(minObserved)) {
			minObserved = env.ObservedAt
		}
		if env.FactKind == facts.ObservabilityCoverageWarningFactKind {
			warning, err := schemadecode.DecodeObservabilityCoverageWarning(env)
			if err != nil {
				q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return Result{}, fatal
				}
				if isQuarantined {
					quarantined = append(quarantined, q)
				}
				continue
			}
			if strings.EqualFold(deref(warning.Outcome), "partial") {
				blocking++
			}
			continue
		}
		if env.IsTombstone {
			asset, ok, err := buildAsset(env)
			if err != nil {
				q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return Result{}, fatal
				}
				if isQuarantined {
					quarantined = append(quarantined, q)
				}
				continue
			}
			if ok {
				deletions = append(deletions, pgobs.Deletion{
					AssetID:      asset.AssetID,
					FencingToken: env.FencingToken,
					ObservedAt:   env.ObservedAt,
				})
			}
			continue
		}
		asset, ok, err := buildAsset(env)
		if err != nil {
			q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return Result{}, fatal
			}
			if isQuarantined {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if ok {
			assets = append(assets, asset)
		}
	}

	complete := req.ReconcileComplete && blocking == 0 && len(quarantined) == 0
	write := pgobs.GenerationWrite{
		ScopeID:         req.ScopeID,
		GenerationID:    req.GenerationID,
		Assets:          assets,
		Deletions:       deletions,
		Complete:        complete,
		FencingToken:    maxToken,
		HasFencingToken: hasToken,
		PruneWatermark:  minObserved,
	}
	written, err := p.Writer.ReplaceScopeGeneration(ctx, write)
	if err != nil {
		return Result{}, fmt.Errorf("write observability_assets_current: %w", err)
	}
	result := Result{
		WriteResult:      written,
		Built:            len(assets),
		Complete:         complete,
		BlockingWarnings: blocking,
		Quarantined:      quarantined,
	}
	p.record(ctx, req, result, time.Since(start))
	return result, nil
}

func (p *Projector) record(ctx context.Context, req Request, res Result, elapsed time.Duration) {
	if p.Instruments != nil {
		p.Instruments.RecordObservabilityAssetRows(ctx, "projected", res.Upserted)
		p.Instruments.RecordObservabilityAssetRows(ctx, "stale_skipped", res.StaleSkipped)
		p.Instruments.RecordObservabilityAssetRows(ctx, "deleted", res.Deleted)
		p.Instruments.RecordObservabilityAssetRows(ctx, "pruned", res.Pruned)
		p.Instruments.RecordObservabilityAssetRows(ctx, "quarantined", int64(len(res.Quarantined)))
	}
	slog.InfoContext(ctx, "observability assets projection completed",
		slog.String("scope_id", req.ScopeID),
		slog.String("generation_id", req.GenerationID),
		slog.Int("built_count", res.Built),
		slog.Int64("upserted_count", res.Upserted),
		slog.Int64("stale_skipped_count", res.StaleSkipped),
		slog.Int64("deleted_count", res.Deleted),
		slog.Int64("pruned_count", res.Pruned),
		slog.Int("quarantined_count", len(res.Quarantined)),
		slog.Int("blocking_warning_count", res.BlockingWarnings),
		slog.Bool("complete", res.Complete),
		slog.Bool("superseded", res.Superseded),
		slog.String("prune_status", res.PruneStatus),
		slog.String("prune_fence_source", res.PruneFenceSource),
		slog.Float64("duration_seconds", elapsed.Seconds()),
	)
}
