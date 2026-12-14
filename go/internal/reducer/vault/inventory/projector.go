// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/clock"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Writer persists one scope generation into vault_inventory_current.
// *pgvault.Store implements it.
type Writer interface {
	Replace(ctx context.Context, write pgvault.Write) (pgvault.Result, error)
}

// Projector projects a scope generation's Vault structural facts into
// vault_inventory_current. The secrets_iam_trust_chain handler calls it after
// its own read-model write commits.
type Projector struct {
	FactLoader  factload.FactLoader
	Writer      Writer
	Instruments *telemetry.Instruments
	// Clock times each projection for the completion log. Nil falls back to
	// clock.System().
	Clock clock.Clock
}

var (
	errFactLoaderRequired = errors.New("vault inventory projector fact loader is required")
	errWriterRequired     = errors.New("vault inventory projector writer is required")
)

// NewProjector builds a Projector.
func NewProjector(loader factload.FactLoader, writer Writer, instruments *telemetry.Instruments) *Projector {
	return &Projector{FactLoader: loader, Writer: writer, Instruments: instruments}
}

// ProjectVaultInventory loads the scope generation's Vault facts and replaces
// the scope's vault_inventory_current rows. It records quarantined facts
// under the secrets_iam_trust_chain domain and returns their count so the
// caller can surface it in its result sub-signals. A generation with no Vault
// rows to write (no entries, no tombstones, no complete snapshot), such as
// every AWS, Kubernetes, or GCP trust-chain scope, skips the write: no
// Postgres transaction, no advisory lock, and no completion log. A load or
// write error is returned so the hosting intent fails and retries; the write
// is idempotent.
func (p *Projector) ProjectVaultInventory(ctx context.Context, scopeID, generationID string) (int, error) {
	if p == nil || p.FactLoader == nil {
		return 0, errFactLoaderRequired
	}
	if p.Writer == nil {
		return 0, errWriterRequired
	}
	start := p.now()
	envelopes, err := factload.LoadFactsForKinds(ctx, p.FactLoader, scopeID, generationID, factKinds)
	if err != nil {
		return 0, fmt.Errorf("load vault inventory facts: %w", err)
	}
	b, err := buildWrite(envelopes, scopeID, generationID)
	if err != nil {
		return 0, err
	}
	inputInvalid := factdecode.RecordQuarantinedFacts(ctx, p.Instruments, reducercontract.DomainSecretsIAMTrustChain,
		scopeID, generationID, b.quarantined)
	if len(b.write.Entries) == 0 && len(b.write.Deletions) == 0 && b.write.Snapshot == nil {
		p.Instruments.RecordCurrentStateReadModelRows(ctx, pgvault.Table, "quarantined", int64(inputInvalid))
		return inputInvalid, nil
	}
	result, err := p.Writer.Replace(ctx, b.write)
	if err != nil {
		return inputInvalid, fmt.Errorf("write %s: %w", pgvault.Table, err)
	}
	p.record(ctx, scopeID, generationID, b, inputInvalid, result, p.now().Sub(start))
	return inputInvalid, nil
}

func (p *Projector) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return clock.System().Now()
}

func (p *Projector) record(ctx context.Context, scopeID, generationID string, b built, inputInvalid int, result pgvault.Result, duration time.Duration) {
	inst := p.Instruments
	table := pgvault.Table
	if result.Superseded {
		inst.RecordCurrentStateReadModelRows(ctx, table, "superseded", result.StaleSkipped)
	} else {
		inst.RecordCurrentStateReadModelRows(ctx, table, "projected", result.Upserted)
		inst.RecordCurrentStateReadModelRows(ctx, table, "stale_skipped", result.StaleSkipped)
	}
	inst.RecordCurrentStateReadModelRows(ctx, table, "deleted", result.Deleted)
	inst.RecordCurrentStateReadModelRows(ctx, table, "pruned", result.Pruned)
	inst.RecordCurrentStateReadModelRows(ctx, table, "quarantined", int64(inputInvalid))
	reason, level := fenceRejectionReason(result.Superseded, result.StaleSkipped)
	snapshot := "complete"
	if b.write.Snapshot == nil {
		snapshot = "partial"
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int64("vault_inventory.stale_skipped", result.StaleSkipped),
		attribute.Int64("vault_inventory.pruned", result.Pruned),
		attribute.String("vault_inventory.snapshot", snapshot),
		attribute.String("vault_inventory.fence_rejection_reason", reason),
	)
	slog.Log(ctx, level, "vault inventory read model projection completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.String("read_model", table),
		slog.String("snapshot", snapshot),
		slog.Int("built_count", len(b.write.Entries)+len(b.write.Deletions)),
		slog.Int64("upserted_count", result.Upserted),
		slog.Int64("stale_skipped_count", result.StaleSkipped),
		slog.Int64("deleted_count", result.Deleted),
		slog.Int64("pruned_count", result.Pruned),
		slog.Int("quarantined_count", inputInvalid),
		slog.Bool("superseded", result.Superseded),
		slog.String("fence_rejection_reason", reason),
		slog.Float64("duration_seconds", duration.Seconds()),
	)
}

// fenceRejectionReason names why rows were skipped (#12769) and the
// completion log level: superseded_generation (INFO), stale_fence (WARN), or
// none (INFO).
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
