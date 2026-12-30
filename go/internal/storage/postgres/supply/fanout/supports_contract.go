// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The supports contract (#10880 PR-B1). It is separate from the winners
// contract: supports feed no winners until PR-C, and a winners bump would run a
// full resweep on every instance for no change in winner output.

// SupplyChainImpactSupportsContractVersion is this binary's supports contract
// version. It aliases pgshared.SupplyChainImpactSupportsContractVersion, the
// single definition the marker rows stamp, so the pin and the fills cannot
// drift. It was the suffix of the Gen-1 backfill marker, and it still bounds
// the contract_version the surviving online fills may stamp on their marker
// rows. Bump the pgshared definition only when the support rows for the same
// facts change: a change to the columns the upsert derives, or to the
// statements that decide which supports exist (the retraction delete). The
// pin test fails on any covered statement change until the version is bumped
// with its new hash pinned.
const SupplyChainImpactSupportsContractVersion = pgshared.SupplyChainImpactSupportsContractVersion

// supplyChainImpactSupportsWriterSetting is the transaction setting the
// maintainer's writer carries. The fence trigger on fact_records (migration 338)
// skips rows written under it; every other writer of finding facts marks its
// scope dirty.
const (
	supplyChainImpactSupportsWriterSettingName  = "eshu.supply_chain_impact_supports_writer"
	supplyChainImpactSupportsWriterSettingValue = "supports_v1"
)

// setSupplyChainImpactSupportsWriterSQL sets the writer setting for the current
// transaction (is_local = true), the same pattern as migration 139.
const setSupplyChainImpactSupportsWriterSQL = `SELECT set_config('` + supplyChainImpactSupportsWriterSettingName + `', '` + supplyChainImpactSupportsWriterSettingValue + `', true)`

// SupplyChainImpactSupportsContractPins pins each supports contract version to
// the hash of the statements it names. A version maps to exactly one hash.
var SupplyChainImpactSupportsContractPins = map[int]string{
	// Re-pinned, not bumped, when #10880 PR-C1 a added the fill-only stable_fact_key
	// column: TestStableFactKeyDoesNotChangeTheVersion1Statements proves the covered
	// statements differ from the previous pin only by that column.
	//
	// Re-pinned again, not bumped, when #10880 B3a made the write-on-change guard
	// ignore the per-pass payload keys intent_id and cause on both sides of its
	// payload compare: TestSupportsGuardDoesNotChangeTheVersion1Statements proves the
	// covered statements differ from the C1 pin only by that two-key strip, and the
	// stored payload and every derived column are unchanged, so no support row changes
	// and no backfill is owed.
	//
	// Re-pinned again, not bumped, when #10880 PR-C2 h appended the writer's
	// in-memory upsert: the support rows for the same facts are unchanged, and
	// TestSupportRowsUpsertDiffersFromFactDerivedOnlyInTheSource proves the
	// appended statement differs from the fact-derived upsert only in the row
	// source. Re-derived on the lane-E rebase onto main (which carries B3a's
	// guard strip): the covered upserts are the guarded ones.
	//
	// Re-pinned again, not bumped, when #9975 round 6 added the fill-only
	// key_presence column: both upserts additionally fill key_presence from
	// the payload-derived bitmask, and TestRowsUpsertOnlyAppendsToTheVersion1Contract
	// proves the stripped statements still hash to the previous pin, so no
	// existing statement changed beyond that column. No supports backfill is
	// owed: existing rows keep their derived columns, and the key-presence
	// fill backfills the new bits under its own marker.
	//
	// Re-pinned again, not bumped, when #11780 moved the in-memory upsert's
	// payload cast into the unnest argument so each payload is parsed once per
	// row: TestSupportRowsCastOnceOnlyChangesTheRowSource proves the statements
	// hash to the previous pin with the old row source, and
	// TestSupplyChainImpactSupportsRowsCastOnceLive proves both statements
	// store the same rows, so no supports backfill is owed.
	//
	// Re-pinned again, not bumped, when #11943 Stage 1 added the fill-only
	// owner_scope_id column (migration 408, O(1) constant default ''): existing
	// rows stay readable via the dual-compatible fallback predicate until
	// rewritten, so no supports backfill or 503 outage is owed.
	//
	// Re-pinned again, not bumped, when #11943 Stage 2B-1 widened owner_scope_id
	// attribution to sbom_attestation:, sbom-attestation:, scanner-worker:,
	// scanner_worker:, and non-derived image: (explicitly excluding
	// image://derived/): TestRowsUpsertOnlyAppendsToTheVersion1Contract proves
	// stripping owner_scope_id hashes cleanly back to the pre-#11943 pin, and
	// supply_chain_impact_owner_scope_fill_v2 (contract_version = 1) repairs
	// pre-existing rows online with zero 503 SupportsNotReadyError outage.
	//
	// Re-pinned again, not bumped, when #12366 added the fill-only
	// known_exploited column (migration 537, arbiter Option C): both upserts
	// additionally fill known_exploited from the payload expression, and
	// TestKnownExploitedOnlyAppendsToTheVersion1Contract proves the
	// statements stripped of that column hash back to the previous pin
	// (a5fcefe1...), so no existing statement changed beyond that column and
	// no supports backfill or 503 outage is owed: existing rows keep FALSE
	// until the known-exploited fill backfills them under its own marker.
	//
	// Re-pinned again, not bumped, when #12310 appended a non-empty
	// subject_id:host_instance_id discriminator (top-level or provenance
	// fallback) to canonical_key when subject_digest is empty and widened
	// owner_scope_id attribution to aws-ssm:// (matching Go
	// ResolveAssetOwnerScopeID): existing container and repository support rows
	// produce the byte-identical canonical_key and owner_scope_id, and
	// owner_scope_fill_v2 repairs any pre-existing aws-ssm:// rows online with
	// zero 503 outage.
	//
	// Re-pinned again, not bumped, when #12921 retired the Gen-1 supports
	// backfill and its readiness gate: the covered list drops the backfill
	// chunk read, the marker completion with its dirty-fence recheck, and the
	// readiness predicate. No covered writer statement changed, so the support
	// rows for the same facts are unchanged and no backfill is owed; the
	// historical differential pins in the tests drop the same three retired
	// statements from every era's list.
	1: "61fefa40ccefdf659e621b7778d82c0058eb3056d6105f7eed4529b8f358d2cf",
}

// SupplyChainImpactSupportsContractStatements returns, in a fixed order, the
// statements whose text decides which supports exist and what they hold: the
// writer's upsert (which also writes operator-scope rows, since the operator
// pass runs through the same writer), the retraction delete, and the writer
// setting the fence trigger reads. The Gen-1 backfill chunk, marker
// completion, and readiness predicate left the list when #12921 retired them.
func SupplyChainImpactSupportsContractStatements() []string {
	return []string{
		UpsertSupplyChainImpactSupportsSQL,
		deleteRetractedSupplyChainImpactSupportsSQL,
		setSupplyChainImpactSupportsWriterSQL,
		// Appended by #10880 PR-C2 h: the writer's in-memory upsert. It derives the same
		// rows as the first statement from the rows the writer holds instead of from the
		// fact rows, which TestSupportRowsUpsertDiffersFromFactDerivedOnlyInTheSource proves.
		UpsertSupplyChainImpactSupportRowsSQL,
	}
}

// SupplyChainImpactSupportsContractHashOf is the hex SHA-256 of statements, each
// length-prefixed so no two statement lists share a digest.
func SupplyChainImpactSupportsContractHashOf(statements []string) string {
	h := sha256.New()
	for _, stmt := range statements {
		_, _ = fmt.Fprintf(h, "%d:%s\n", len(stmt), stmt)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// verifySupportsContractPin returns an error unless statements hash to the pin
// of version.
func verifySupportsContractPin(version int, statements []string, pins map[int]string) error {
	pinned, ok := pins[version]
	if !ok {
		return fmt.Errorf("supports contract version %d has no pinned hash", version)
	}
	if got := SupplyChainImpactSupportsContractHashOf(statements); got != pinned {
		return fmt.Errorf("supports contract version %d pins hash %s, statements hash to %s: bump the version or re-pin with a differential proof", version, pinned, got)
	}
	return nil
}

// SupplyChainImpactBeginner adapts a postgres Beginner into the fanout
// supports writer surface: committing support upserts atomically with the
// caller's fact writes.
type SupplyChainImpactBeginner struct {
	// Beginner opens the writer transaction.
	Beginner db.Beginner
	// Instruments counts the support rows the writer transaction appends.
	// Nil is safe and records nothing.
	Instruments *telemetry.Instruments
}

// supplyChainImpactTx is the fanout writer transaction: the supports and
// first-seen writes plus the pending telemetry counts they hold until
// commit. The root package keeps its own winners transaction type; the
// root adapters convert between the two over the shared pending maps.
type supplyChainImpactTx struct {
	tx          db.Transaction
	instruments *telemetry.Instruments
	// captureCtx carries the trace of the last recorded statement.
	captureCtx context.Context
	// pendingSupports holds support rows written, by action, until commit
	// counts them.
	pendingSupports map[string]int64
	// pendingStoredKeyMissing and pendingStoredKeyFallback hold the stored
	// rows read with no stable key, and through the fact fallback, until
	// commit counts them.
	pendingStoredKeyMissing, pendingStoredKeyFallback int64
}

// BeginSupplyChainImpactTx opens a transaction wrapped in the reducer's
// supply-chain impact writer surface. It first sets the fence setting for the
// transaction, so the fact rows the writer writes never mark a scope dirty. The
// method lives beside the supports contract it serves, keeping the winners store
// file under its line cap.
func (b SupplyChainImpactBeginner) BeginSupplyChainImpactTx(
	ctx context.Context,
) (*supplyChainImpactTx, error) {
	tx, err := b.Beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, setSupplyChainImpactSupportsWriterSQL); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("set supply chain impact supports writer setting: %w", err)
	}
	return &supplyChainImpactTx{tx: tx, instruments: b.Instruments}, nil
}
