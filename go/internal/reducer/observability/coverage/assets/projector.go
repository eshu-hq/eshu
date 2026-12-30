// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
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
	// ProbeScope answers the #12436 zero-refresh probe for one scope
	// generation: whether the scope owns any observability_assets_current row, and whether a different
	// generation is active.
	ProbeScope(ctx context.Context, scopeID, generationID string) (pgobs.ScopeProbe, error)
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
	// Clock measures projection duration for telemetry. Nil falls back to
	// clock.System() so replay and tests can inject a deterministic clock.
	Clock clock.Clock
}

func (p *Projector) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return clock.System().Now()
}

// NewProjector builds a Projector over writer.
func NewProjector(writer Writer, instruments *telemetry.Instruments) *Projector {
	return &Projector{Writer: writer, Instruments: instruments}
}

// ScopeProbe is the #12436 zero-refresh probe answer; see
// [pgobs.ScopeProbe].
type ScopeProbe = pgobs.ScopeProbe

// ProbeScope answers the #12436 zero-refresh probe for one scope generation.
// The reducer's zero-refresh path calls it under the scope's conflict lease:
// a superseded generation is acked without touching the graph or the read
// model, a scope with no prior rows is acked as a no-op, and only a scope
// with prior rows on its active generation is pruned.
func (p *Projector) ProbeScope(ctx context.Context, scopeID, generationID string) (ScopeProbe, error) {
	if p == nil || p.Writer == nil {
		return ScopeProbe{}, fmt.Errorf("observability assets projector writer is required")
	}
	probe, err := p.Writer.ProbeScope(ctx, scopeID, generationID)
	if err != nil {
		return ScopeProbe{}, fmt.Errorf("probe observability assets rows: %w", err)
	}
	return probe, nil
}

// Project decodes the generation's observability facts, quarantines malformed
// payloads, evaluates completeness, and persists the generation transactionally.
func (p *Projector) Project(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.Writer == nil {
		return Result{}, fmt.Errorf("observability assets projector writer is required")
	}
	start := p.now()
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
			if field := blankAssetIdentityField(env, asset); ok && field != "" {
				quarantined = append(quarantined, blankIdentityQuarantine(env, field))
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
		if field := blankAssetIdentityField(env, asset); ok && field != "" {
			quarantined = append(quarantined, blankIdentityQuarantine(env, field))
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
	p.record(ctx, req, result, p.now().Sub(start))
	return result, nil
}

// blankAssetIdentityField names the first identity component a built asset
// is missing, or "" when the asset carries a complete stable key. Schema
// decode rejects a missing required identity today, but presence checks do
// not prove a non-blank trimmed identity for every kind, and a blank
// component would either collapse distinct objects onto one asset row or
// fail the store's whole-batch key validation. A zero observed_at fails
// the same store validation, so it quarantines the same way.
func blankAssetIdentityField(env facts.Envelope, asset pgobs.Asset) string {
	switch {
	case strings.TrimSpace(asset.SourceInstanceID) == "":
		return "source_instance_id"
	case strings.TrimSpace(asset.ProviderObjectUID) == "":
		return "provider_object_uid"
	case env.ObservedAt.IsZero():
		return "observed_at"
	default:
		return ""
	}
}

func blankIdentityQuarantine(env facts.Envelope, field string) factdecode.QuarantinedFact {
	q, _, _ := factdecode.PartitionDecodeFailures(env, factdecode.BlankIdentityError(env.FactKind, field))
	return q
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
