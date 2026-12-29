// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Exact-phase waits (#11104). A phase_committed deferral whose map row names
// a keyspace and phase parks on the exact key {scope_id, generation_id,
// keyspace, phase} instead of the coarse {scope_id, generation_id}. The key
// stands for one graph_projection_phase_state row: the generation's own phase,
// with acceptance_unit_id = scope_id and source_run_id = generation_id, the
// row the cross-repo handler gate reads (crossRepoBackwardEvidenceReadinessKey)
// and the deferred-backfill fan-in publishes. The coarse Upsert wake matches
// waits_for_key by JSONB equality, so it never touches an exact key; the exact
// wake below is the only in-tx path that reopens one, plus the post-commit
// re-wake, the audit, and the backstop.

// ec2InstanceNodeAcceptanceUnitPrefix is the acceptance unit
// DomainEC2InstanceNodeMaterialization publishes its canonical-nodes phase
// under, mirrored from the reducer's ec2InstanceNodeAcceptanceUnitPrefix
// (aws_relationship_instance_node_readiness.go) and pinned by
// TestEC2InstanceNodesDeferralParksOnExactEC2Phase.
const ec2InstanceNodeAcceptanceUnitPrefix = "ec2_instance_node_materialization:"

// waitingPhaseRequirement is the (keyspace, phase) a phase-exact wait names.
// The zero value means a coarse wait. AcceptanceUnitPrefix is the map-row
// template for a unit published as <prefix><scope_id>; AcceptanceUnitID is
// the concrete unit a parked key carries. Neither set means the scope's own
// unit (acceptance_unit_id = scope_id).
type waitingPhaseRequirement struct {
	Keyspace             string
	Phase                string
	AcceptanceUnitPrefix string
	AcceptanceUnitID     string
}

// exact reports whether the requirement names one phase row.
func (r waitingPhaseRequirement) exact() bool {
	return r.Keyspace != "" && r.Phase != ""
}

// acceptanceUnitID resolves the concrete acceptance unit for one scope: the
// parked key's unit first, then the map template's prefixed unit, then the
// scope itself.
func (r waitingPhaseRequirement) acceptanceUnitID(scopeID string) string {
	if r.AcceptanceUnitID != "" {
		return r.AcceptanceUnitID
	}
	if r.AcceptanceUnitPrefix != "" {
		return fmt.Sprintf("%s%s", r.AcceptanceUnitPrefix, scopeID)
	}
	return scopeID
}

// phaseRequirement returns the exact requirement a map row enrolls, or the
// zero value for a coarse row.
func (d WaitingDeferral) phaseRequirement() waitingPhaseRequirement {
	if d.WaitsForKind != WaitingKindPhaseCommitted || d.Keyspace == "" || d.Phase == "" {
		return waitingPhaseRequirement{}
	}
	return waitingPhaseRequirement{
		Keyspace: string(d.Keyspace), Phase: string(d.Phase),
		AcceptanceUnitPrefix: d.AcceptanceUnitPrefix,
	}
}

// waitingExactPhaseKey renders the waits_for key of a phase-exact wait. It
// reports false when the scope or generation is blank or the requirement is
// not exact.
func waitingExactPhaseKey(scopeID, generationID string, req waitingPhaseRequirement) (string, bool) {
	scope := strings.TrimSpace(scopeID)
	gen := strings.TrimSpace(generationID)
	if scope == "" || gen == "" || !req.exact() {
		return "", false
	}
	key := waitingKey{
		ScopeID: scope, GenerationID: gen, Keyspace: req.Keyspace, Phase: req.Phase,
	}
	// Only a prefixed unit is spelled out, so own-unit exact keys (the
	// backward-evidence shape parked before #12919) stay byte-identical and
	// pre-upgrade rows still match their wake and audit keys.
	if req.AcceptanceUnitPrefix != "" {
		key.AcceptanceUnitID = req.acceptanceUnitID(scope)
	}
	raw, err := json.Marshal(key)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

// exactPhaseWaitSatisfiedQuery reports whether the generation's own phase row
// committed: the activation phaseReadyQuery shape with all six primary-key
// columns pinned, so a phase another generation, scope, keyspace, phase, or
// acceptance unit published never satisfies it (a coarse any-phase check
// would satisfy at park time and spin). $1 scope_id, $2 generation_id,
// $3 keyspace, $4 phase, $5 acceptance_unit_id (the scope itself for an
// own-unit wait, <prefix><scope_id> for a prefixed one, #12919).
const exactPhaseWaitSatisfiedQuery = `
SELECT EXISTS (
    SELECT 1 FROM graph_projection_phase_state
    WHERE scope_id = $1 AND acceptance_unit_id = $5
      AND source_run_id = $2 AND generation_id = $2
      AND keyspace = $3 AND phase = $4
)
`

// exactPhaseWaitSatisfied evaluates exactPhaseWaitSatisfiedQuery.
func exactPhaseWaitSatisfied(ctx context.Context, database db.ExecQueryer, scopeID, generationID string, req waitingPhaseRequirement) (bool, error) {
	var satisfied bool
	if err := querySingleRow(ctx, database, exactPhaseWaitSatisfiedQuery,
		[]any{scopeID, generationID, req.Keyspace, req.Phase, req.acceptanceUnitID(scopeID)}, &satisfied); err != nil {
		return false, fmt.Errorf("check exact phase waiting satisfaction: %w", err)
	}
	return satisfied, nil
}

// exactPhaseEnrollment is the set of (keyspace, phase) pairs some deferral map
// row parks on, derived once from WaitingDeferralMap so Upsert never sends an
// exact wake for a phase nobody waits on.
func exactPhaseEnrollment() map[waitingPhaseRequirement]bool {
	exactPhaseEnrollmentOnce.Do(func() {
		cachedExactPhaseEnrollment = exactPhaseEnrollmentFrom(WaitingDeferralMap())
	})
	return cachedExactPhaseEnrollment
}

// exactPhaseEnrollmentFrom derives the enrollment set from a map.
func exactPhaseEnrollmentFrom(entries []WaitingDeferral) map[waitingPhaseRequirement]bool {
	out := map[waitingPhaseRequirement]bool{}
	for _, entry := range entries {
		if req := entry.phaseRequirement(); req.exact() {
			out[req] = true
		}
	}
	return out
}

var (
	exactPhaseEnrollmentOnce   sync.Once
	cachedExactPhaseEnrollment map[waitingPhaseRequirement]bool
)

// exactPhaseWakeKeys returns the distinct exact wait keys the published rows
// satisfy: enrolled (keyspace, phase, acceptance-unit) triples on a
// generation's row (source_run_id = generation_id). The row's acceptance
// unit selects the template: the scope itself for an own-unit wait, or
// <prefix><scope_id> for a prefixed one (#12919), recovered as the unit's
// scope suffix. A unit that is neither (for example a payload entity key)
// names no template, so a sibling canonical-nodes publish such as
// aws_resource_materialization never wakes the EC2 wait and sends no extra
// statement.
func exactPhaseWakeKeys(rows []phasecontract.PhaseState, enrolled map[waitingPhaseRequirement]bool) []exactPhaseWakeKey {
	var out []exactPhaseWakeKey
	seen := map[string]bool{}
	for _, row := range rows {
		if row.Key.SourceRunID != row.Key.GenerationID {
			continue
		}
		req := waitingPhaseRequirement{Keyspace: string(row.Key.Keyspace), Phase: string(row.Phase)}
		if unit := strings.TrimSpace(row.Key.AcceptanceUnitID); unit != strings.TrimSpace(row.Key.ScopeID) {
			prefix, ok := strings.CutSuffix(unit, strings.TrimSpace(row.Key.ScopeID))
			if !ok {
				continue
			}
			req.AcceptanceUnitPrefix = prefix
		}
		if !enrolled[req] {
			continue
		}
		key, ok := waitingExactPhaseKey(row.Key.ScopeID, row.Key.GenerationID, req)
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, exactPhaseWakeKey{
			scopeID: strings.TrimSpace(row.Key.ScopeID), generationID: strings.TrimSpace(row.Key.GenerationID),
			req: req, keyJSON: key,
		})
	}
	return out
}

// exactPhaseWakeKey is one exact wake target.
type exactPhaseWakeKey struct {
	scopeID, generationID string
	req                   waitingPhaseRequirement
	keyJSON               string
}

// wakeExactPhaseWaits reopens the phase-exact waits the published rows
// satisfy. site is telemetry.WaitingWakeSitePhaseExactInTx inside the
// publishing transaction or telemetry.WaitingWakeSitePhaseExactPostCommit
// after it committed. Each statement logs one structured line with the
// reopened count: INFO when it reopened a waiter, DEBUG for a no-op, so a
// fan-in that publishes many partitions with nobody waiting stays quiet at
// INFO. The counter records the outcome of every statement.
func wakeExactPhaseWaits(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	site string,
	rows []phasecontract.PhaseState,
	now time.Time,
) error {
	for _, target := range exactPhaseWakeKeys(rows, exactPhaseEnrollment()) {
		reopened, _, err := wakeWaitingByKey(ctx, database, instruments, site,
			WaitingKindPhaseCommitted, target.keyJSON, now)
		if err != nil {
			return fmt.Errorf("wake exact phase waits %s/%s: %w", target.req.Keyspace, target.req.Phase, err)
		}
		level := slog.LevelDebug
		if reopened > 0 {
			level = slog.LevelInfo
		}
		slog.Log(ctx, level, "reducer exact phase wake",
			slog.String(telemetry.LogKeyScopeID, target.scopeID),
			slog.String(telemetry.LogKeyGenerationID, target.generationID),
			slog.String("keyspace", target.req.Keyspace),
			slog.String("phase", target.req.Phase),
			slog.String("wake_site", site),
			slog.Int64("reopened", reopened))
	}
	return nil
}

// PostCommitExactPhaseWakeTimeout bounds the post-commit exact-phase re-wake
// (#11104). The re-wake runs detached from the publisher's context (a
// committed partition still re-wakes when a sibling partition cancels the
// pass), so this is its only bound. A healthy wake is one index probe plus
// at most a few row updates (0.07 ms measured); five seconds covers a wait
// behind a concurrent wake's row locks while staying far below the 5-minute
// audit interval, which reopens anything a timed-out re-wake missed. It
// matches the package's other detached post-commit writes (the config
// artifact failure record).
const PostCommitExactPhaseWakeTimeout = 5 * time.Second

// WakeExactPhaseWaitsAfterCommit re-wakes the phase-exact waits the rows
// satisfy after the publishing transaction committed (#11104). A waiter that
// parked inside the publisher's open window (its park-time check could not
// see the uncommitted phase, and the in-tx wake ran before its wait row
// existed) is reopened here. It runs on the pool connection, never on the
// committed transaction, detached from the caller's cancellation and bounded
// by PostCommitExactPhaseWakeTimeout. A failure or timeout is logged at
// ERROR and metered (outcome=error), never returned: the phase already
// committed, and the audit plus the 10-minute backstop still bound the miss.
func WakeExactPhaseWaitsAfterCommit(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	rows []phasecontract.PhaseState,
) {
	wakeExactPhaseWaitsAfterCommitWithin(ctx, database, instruments, rows, PostCommitExactPhaseWakeTimeout)
}

// wakeExactPhaseWaitsAfterCommitWithin is WakeExactPhaseWaitsAfterCommit with
// an explicit bound, so the timeout path is testable without a five-second
// wait.
func wakeExactPhaseWaitsAfterCommitWithin(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	rows []phasecontract.PhaseState,
	timeout time.Duration,
) {
	wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := wakeExactPhaseWaits(wakeCtx, database, instruments,
		telemetry.WaitingWakeSitePhaseExactPostCommit, rows, time.Now().UTC()); err != nil {
		logPostCommitExactPhaseWakeError(context.WithoutCancel(ctx), rows, err)
	}
}

// WakePhaseWaitsAfterCommit re-wakes both coarse ({scope_id, generation_id})
// and exact phase_committed waits after a tx-backed phase publish commits
// (#11104, #11250). Each leg runs detached from caller cancellation, bounded
// by PostCommitExactPhaseWakeTimeout, and logs without returning errors so an
// already-committed publish never fails.
func WakePhaseWaitsAfterCommit(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	rows []phasecontract.PhaseState,
) {
	wakeCoarsePhaseWaitsAfterCommitWithin(ctx, database, instruments, rows, PostCommitExactPhaseWakeTimeout)
	WakeExactPhaseWaitsAfterCommit(ctx, database, instruments, rows)
}

// wakeCoarsePhaseWaitsAfterCommitWithin re-wakes the coarse phase_committed
// keys ({scope_id, generation_id}) for rows on the pool after commit (#11250).
func wakeCoarsePhaseWaitsAfterCommitWithin(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	rows []phasecontract.PhaseState,
	timeout time.Duration,
) {
	wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	now := time.Now().UTC()
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		key := waitingScopeGenerationKey(row.Key.ScopeID, row.Key.GenerationID)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if _, _, err := wakeWaitingByKey(wakeCtx, database, instruments, telemetry.WaitingWakeSitePhaseCoarsePostCommit,
			WaitingKindPhaseCommitted, key, now); err != nil {
			slog.WarnContext(context.WithoutCancel(ctx),
				"reducer post-commit coarse phase wake failed; the audit and backstop still bound the miss",
				slog.String("queue", "reducer"),
				slog.String("op", "phase_publish_post_commit_coarse_wake"),
				slog.String(telemetry.LogKeyScopeID, row.Key.ScopeID),
				slog.String(telemetry.LogKeyGenerationID, row.Key.GenerationID),
				slog.String("error", err.Error()),
				slog.String(telemetry.LogKeyOutcome, telemetry.WaitingWakeOutcomeError),
			)
		}
	}
}

// logPostCommitExactPhaseWakeError records a failed post-commit exact-phase
// re-wake at ERROR, naming the first row's scope and generation (the fan-in
// publishes one partition per call).
func logPostCommitExactPhaseWakeError(ctx context.Context, rows []phasecontract.PhaseState, err error) {
	attrs := []any{
		slog.String("queue", "reducer"),
		slog.String("op", "phase_publish_post_commit_wake"),
		slog.String("error", err.Error()),
	}
	if len(rows) > 0 {
		attrs = append(attrs,
			slog.String(telemetry.LogKeyScopeID, rows[0].Key.ScopeID),
			slog.String(telemetry.LogKeyGenerationID, rows[0].Key.GenerationID))
	}
	attrs = append(attrs, slog.String(telemetry.LogKeyOutcome, telemetry.WaitingWakeOutcomeError))
	slog.ErrorContext(ctx,
		"reducer post-commit exact phase wake failed; the audit and backstop still bound the miss",
		attrs...)
}
