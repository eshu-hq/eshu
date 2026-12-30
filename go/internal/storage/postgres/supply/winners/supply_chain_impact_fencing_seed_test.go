// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainImpactSeedSQL is the frozen pre-squash 154 seed block,
// re-applied verbatim below (Wave 2A folded 154 into the baseline
// catalog; the forward-only seed DML is not part of the dump).
const supplyChainImpactSeedSQL = `DO $$
DECLARE
    watermark_floor BIGINT;
    current_last_value BIGINT;
    current_is_called BOOLEAN;
BEGIN
    SELECT COALESCE(MAX(fencing_token), 0) INTO watermark_floor
    FROM supply_chain_impact_write_admission;
    SELECT last_value, is_called INTO current_last_value, current_is_called
    FROM supply_chain_impact_fencing_token_seq;
    IF watermark_floor > current_last_value
        OR (watermark_floor > 0 AND watermark_floor = current_last_value AND NOT current_is_called) THEN
        PERFORM setval('supply_chain_impact_fencing_token_seq', watermark_floor + 1, false);
    END IF;
END $$;`

// Issue #7142: a stale impact pass (a worker that read its evidence early and
// commits after a fresher pass) must not retract or overwrite the fresher pass's
// finding set, and must not add rows the fresher pass did not derive. These
// proofs run the real handler, the real writer and the real Postgres sequence.

// fencingLoader serves one fixed evidence set and can hold a pass inside its
// evidence load, so a test can make an older-token pass finish last.
type fencingLoader struct {
	envelopes []facts.Envelope
	gate      chan struct{}
	entered   chan struct{}
	once      sync.Once
}

func (l *fencingLoader) ListFacts(ctx context.Context, _, _ string) ([]facts.Envelope, error) {
	if l.entered != nil {
		l.once.Do(func() { close(l.entered) })
	}
	if l.gate != nil {
		select {
		case <-l.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return append([]facts.Envelope(nil), l.envelopes...), nil
}

// ListActivePackageManifestDependencyFactsWithRefusals keeps the fencing
// loader on the refusing seam (#10109): it holds no manifest rows, so it
// reports no refusal, matching the pre-lane skip for these proofs.
func (l *fencingLoader) ListActivePackageManifestDependencyFactsWithRefusals(
	context.Context,
	[]string,
	[]string,
) ([]facts.Envelope, bool, error) {
	return nil, false, nil
}

// fencingEvidence derives exactly one finding, anchored to repositoryID: an npm
// package a repository consumes at an affected version.
func fencingEvidence(repositoryID string) []facts.Envelope {
	return []facts.Envelope{
		{
			FactID: "cve:" + repositoryID, FactKind: chain.VulnerabilityCVEFactKind,
			Payload: map[string]any{"cve_id": replaceSetLiveCVE, "advisory_id": replaceSetLiveCVE, "cvss_score": 8.1, "aliases": []any{replaceSetLiveCVE}},
		},
		{
			FactID: "affected:" + repositoryID, FactKind: chain.VulnerabilityAffectedPackageFactKind,
			Payload: map[string]any{
				"cve_id": replaceSetLiveCVE, "advisory_id": replaceSetLiveCVE, "package_id": "pkg:npm/example", "ecosystem": "npm",
				"package_name": "example", "affected_versions": []any{"1.2.3"}, "fixed_versions": []any{"1.3.0"},
			},
		},
		{
			FactID: "consume:" + repositoryID, FactKind: "reducer_package_consumption_correlation",
			Payload: map[string]any{
				"package_id": "pkg:npm/example", "relationship_kind": "consumption", "repository_id": repositoryID,
				"dependency_range": "1.2.3", "canonical_writes": 1, "evidence_fact_ids": []any{"lock-1"},
			},
		},
	}
}

func fencingHandler(db *sql.DB, loader *fencingLoader, inst *telemetry.Instruments, logs *bytes.Buffer) supplychaincore.SupplyChainImpactHandler {
	handler := supplychaincore.SupplyChainImpactHandler{
		FactLoader:         loader,
		Writer:             replaceSetWriter(db),
		FencingTokenIssuer: supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: db}},
		Instruments:        inst,
		Now:                func() time.Time { return replaceSetLiveNow },
	}
	if logs != nil {
		handler.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	}
	return handler
}
