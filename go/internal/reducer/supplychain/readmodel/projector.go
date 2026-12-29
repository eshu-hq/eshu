// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Writer persists one scope generation into the supply-chain read models.
// *pgsupply.Store implements it.
type Writer interface {
	ReplaceSBOMComponents(ctx context.Context, write pgsupply.SBOMComponentWrite) (pgsupply.WriteResult, error)
	UpsertScanningAlerts(ctx context.Context, write pgsupply.ScanningAlertWrite) (pgsupply.WriteResult, error)
	PurgeRetiredScopeScanningAlerts(ctx context.Context, scopeID, generationID, retirementHint string) (pgsupply.WriteResult, error)
	UpsertCICD(ctx context.Context, write pgsupply.CICDWrite) (pgsupply.WriteResult, error)
}

// Result reports one projection.
type Result struct {
	pgsupply.WriteResult
	// Built counts rows and tombstones handed to the writer.
	Built int
	// Quarantined lists input_invalid facts. The calling handler records
	// them, deduplicated against its own quarantine list.
	Quarantined []factdecode.QuarantinedFact
	// Repositories counts the scanning alert projection's repository
	// resolution outcomes (#12784). It is nil for every other read model and
	// for a scanning alert projection run without a resolver.
	Repositories *RepositoryResolutionCounts
	// quarantinedByTable attributes Quarantined to the table the fact would
	// have written, for the row metric.
	quarantinedByTable map[string]int
}

func (r *Result) quarantine(table string, env facts.Envelope, err error) error {
	before := len(r.Quarantined)
	if fatal := quarantine(&r.Quarantined, env, err); fatal != nil {
		return fatal
	}
	if len(r.Quarantined) > before {
		if r.quarantinedByTable == nil {
			r.quarantinedByTable = map[string]int{}
		}
		r.quarantinedByTable[table]++
	}
	return nil
}

// Projector projects decoded supply-chain facts into the #12257 read models.
type Projector struct {
	Writer      Writer
	Instruments *telemetry.Instruments
	// Clock times each projection for the completion log. Nil falls back to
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

func (p *Projector) requireWriter(name string) error {
	if p == nil || p.Writer == nil {
		return fmt.Errorf("supply-chain %s read model projector writer is required", name)
	}
	return nil
}

// ownEnvelopes keeps the envelopes of kinds that belong to the scope
// generation being projected. Handlers also load cross-scope or historical
// evidence; projecting it would write another generation's rows under this
// one's scope.
func ownEnvelopes(envelopes []facts.Envelope, scopeID, generationID string, kinds ...string) []facts.Envelope {
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, env := range envelopes {
		if env.ScopeID != scopeID || env.GenerationID != generationID {
			continue
		}
		for _, kind := range kinds {
			if env.FactKind == kind {
				out = append(out, env)
				break
			}
		}
	}
	return out
}

// quarantine classifies a decode or identity error. A non-input_invalid
// error is returned so the intent fails and the queue triages it.
func quarantine(list *[]factdecode.QuarantinedFact, env facts.Envelope, err error) error {
	q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
	if fatal != nil {
		return fatal
	}
	if ok {
		*list = append(*list, q)
	}
	return nil
}

func fenceOf(env facts.Envelope) pgsupply.Fence {
	return pgsupply.Fence{GenerationID: env.GenerationID, Token: env.FencingToken, ObservedAt: env.ObservedAt}
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// timestampError marks an optional timestamp the payload carries but that
// is not RFC 3339. The fact is quarantined rather than stored with a silently
// dropped time.
type timestampError struct{ field string }

func (e timestampError) Error() string {
	return fmt.Sprintf("payload field %q is not an RFC 3339 timestamp", e.field)
}

// parseOptionalTime parses an optional RFC 3339 payload timestamp. Absent or
// blank returns nil.
func parseOptionalTime(kind, field string, value *string) (*time.Time, error) {
	raw := deref(value)
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return nil, factdecode.NewFactDecodeError(kind, &factschema.DecodeError{
			FactKind:       kind,
			Classification: factschema.ClassificationInputInvalid,
			Field:          field,
			Err:            timestampError{field: field},
		})
	}
	utc := parsed.UTC()
	return &utc, nil
}

// record emits the row metric and completion log for one table write.
func (p *Projector) record(ctx context.Context, name, scopeID, generationID string, tables []string, result Result, duration time.Duration) {
	inst := p.Instruments
	upserted, stale, deleted, pruned := int64(0), int64(0), int64(0), int64(0)
	for _, table := range tables {
		t := result.Tables[table]
		if result.Superseded {
			inst.RecordSupplyChainReadModelRows(ctx, table, "superseded", t.StaleSkipped)
		} else {
			inst.RecordSupplyChainReadModelRows(ctx, table, "projected", t.Upserted)
			inst.RecordSupplyChainReadModelRows(ctx, table, "stale_skipped", t.StaleSkipped)
		}
		inst.RecordSupplyChainReadModelRows(ctx, table, "deleted", t.Deleted)
		inst.RecordSupplyChainReadModelRows(ctx, table, "pruned", t.Pruned)
		inst.RecordSupplyChainReadModelRows(ctx, table, "quarantined", int64(result.quarantinedByTable[table]))
		upserted, stale, deleted, pruned = upserted+t.Upserted, stale+t.StaleSkipped, deleted+t.Deleted, pruned+t.Pruned
	}
	reason, level := fenceRejectionReason(result.Superseded, stale)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.Int64("supply_chain.stale_skipped", stale),
		attribute.String("supply_chain.fence_rejection_reason", reason),
	)
	attrs := []any{
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.String("read_model", name),
		slog.Int("built_count", result.Built),
		slog.Int64("upserted_count", upserted),
		slog.Int64("stale_skipped_count", stale),
		slog.Int64("deleted_count", deleted),
		slog.Int64("pruned_count", pruned),
		slog.Int("quarantined_count", len(result.Quarantined)),
		slog.Bool("superseded", result.Superseded),
		slog.String("fence_rejection_reason", reason),
		slog.Float64("duration_seconds", duration.Seconds()),
	}
	if repos := result.Repositories; repos != nil {
		// An unresolved or ambiguous repository keeps its alerts under the
		// raw provider id, which canonical repository filters never match,
		// so the line is WARN whenever either count is non-zero.
		if repos.Unresolved+repos.Ambiguous > 0 {
			level = slog.LevelWarn
		}
		span.SetAttributes(
			attribute.Int("supply_chain.repositories_resolved", repos.Resolved),
			attribute.Int("supply_chain.repositories_unresolved", repos.Unresolved),
			attribute.Int("supply_chain.repositories_ambiguous", repos.Ambiguous),
			attribute.Int64("supply_chain.pruned", pruned),
		)
		attrs = append(attrs,
			slog.Int("repositories_resolved", repos.Resolved),
			slog.Int("repositories_unresolved", repos.Unresolved),
			slog.Int("repositories_ambiguous", repos.Ambiguous),
		)
	}
	slog.Log(ctx, level, "supply chain read model projection completed", attrs...)
}

// fenceRejectionReason names why rows were skipped (#12769) and the
// completion log level. superseded_generation: another generation was
// active, so the whole write was skipped (INFO, the normal outcome of a late
// retry). stale_fence: stored rows outranked some of this write's rows under
// the generation-aware fence (WARN: a stale lease or an older generation's
// late retry reached the rows). none: nothing was skipped (INFO).
func fenceRejectionReason(superseded bool, stale int64) (string, slog.Level) {
	switch {
	case superseded:
		return "superseded_generation", slog.LevelInfo
	case stale > 0:
		return "stale_fence", slog.LevelWarn
	default:
		return "none", slog.LevelInfo
	}
}
