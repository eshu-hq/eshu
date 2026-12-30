// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// clearSupplyChainImpactReplayFlagQuery clears one item's
// cross_scope_replay_required only while its fan-out stamp still equals the
// one the pass saw at claim time (#9740): exactly, fencing token included, or
// without the token when $6 is true (fanOutStampSeenSQL, #11757). A newer
// stamp turns the clear into a no-op (zero rows), so the pass reruns once
// under the newer change. The lease fence matches the acknowledgement's: only
// the worker holding the claim may clear the flag.
var clearSupplyChainImpactReplayFlagQuery = `
UPDATE fact_work_items
SET cross_scope_replay_required = FALSE,
    updated_at = $1
WHERE work_item_id = $2
  AND stage = 'reducer'
  AND lease_owner = $3
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $4
  AND ` + fanOutStampSeenSQL("$5::jsonb", "$6::boolean") + `
`

// clearSupplyChainImpactReplayLeaseQuery re-checks the lease fence when the
// conditional clear matched no row, so a lost lease stays an error (the pass
// must fail and another worker redo it) while a newer stamp is a clean
// no-op (the pass reruns under that stamp).
const clearSupplyChainImpactReplayLeaseQuery = `
SELECT 1
FROM fact_work_items
WHERE work_item_id = $1
  AND stage = 'reducer'
  AND lease_owner = $2
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $3
`

// ClearReplayFlagIfStampSeen clears the calling pass's replay flag while its
// fan-out stamp still equals seen, fenced on its lease like the
// acknowledgement. The compare is exact unless ignoreToken is set, which the
// handler does only for a pass that proved itself disjoint from the stamped
// set (#11757). It reports whether the flag was cleared: false means a newer
// stamp landed since the claim and the pass must rerun.
func (s SupplyChainImpactFanOutStore) ClearReplayFlagIfStampSeen(
	ctx context.Context,
	intent reducercontract.Intent,
	seen map[string]any,
	ignoreToken bool,
) (bool, error) {
	if s.DB == nil {
		return false, errors.New("supply chain impact fan-out database is required")
	}
	expected, err := fanOutStampSeenJSON(seen, ignoreToken)
	if err != nil {
		return false, fmt.Errorf("marshal supply chain impact fan-out stamp: %w", err)
	}
	result, err := s.DB.ExecContext(ctx, clearSupplyChainImpactReplayFlagQuery,
		s.now(), intent.IntentID, s.LeaseOwner, pgshared.ClaimedAtValue(intent), string(expected), ignoreToken)
	if err != nil {
		return false, fmt.Errorf("clear supply chain impact replay flag: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("clear supply chain impact replay flag rows affected: %w", err)
	}
	if affected > 0 {
		return true, nil
	}
	held, err := s.DB.QueryContext(ctx, clearSupplyChainImpactReplayLeaseQuery,
		intent.IntentID, s.LeaseOwner, pgshared.ClaimedAtValue(intent))
	if err != nil {
		return false, fmt.Errorf("recheck supply chain impact replay lease: %w", err)
	}
	leaseHeld := held.Next()
	closeErr := held.Close()
	if err := held.Err(); err != nil {
		return false, fmt.Errorf("iterate supply chain impact replay lease: %w", err)
	}
	if closeErr != nil {
		return false, fmt.Errorf("close supply chain impact replay lease: %w", closeErr)
	}
	if !leaseHeld {
		return false, fmt.Errorf("clear supply chain impact replay flag: lease on %q is no longer held", intent.IntentID)
	}
	return false, nil
}

// The stamp-seen fence (#9740, #11757). Two statements act only while the
// calling pass's stored fan-out stamp is still the one it saw at claim: the
// replay-flag clear (clearSupplyChainImpactReplayFlagQuery) and the stamp
// consume (RecordSupplyChainImpactFanOutStateQuery). A stamp that changed
// since the claim names a change the pass did not prove, so the flag stays
// and the stamp survives for the rerun.
//
// The stamp carries the origin's fencing token (#11613). Each source arrival
// during the pass merges its own token into the stored stamp, so the token is
// the arrival witness: a source pass of the same identity that commits a
// real change moves the token and nothing else. The fences therefore compare
// exactly, token included, by default. A pass that proved itself disjoint
// from the stamped set (it derived none of its CVE ids) may ignore the token:
// it derived nothing the arrival could change, and without that, a long
// unrelated holder reran in full once per arrival burst (#11757). The handler
// decides the mode once and binds the same value into both statements, so
// they cannot disagree about which stamp is "the one seen". A clear that
// matched while the consume did not would leave a stamp on a row whose flag
// was cleared.

// fanOutStampSeenSQL is TRUE when the locked row's stored stamp equals
// seenArg (the seen stamp as jsonb): exactly, or without its fencing token
// when ignoreTokenArg is true, in which case the caller encodes seenArg
// without the token too (fanOutStampSeenJSON). A NULL ignoreTokenArg reads as
// exact, so a missing bind fails closed. The outer CASE guards the jsonb "-"
// operator, which errors on a scalar: a missing, scalar, or array stamp reads
// FALSE, as the plain equality did, so a corrupt stamp never errors the clear
// or the state write.
func fanOutStampSeenSQL(seenArg, ignoreTokenArg string) string {
	stored := `payload->'` + contractsupply.PayloadKeyFanOutOrigin + `'`
	return `(CASE WHEN jsonb_typeof(` + stored + `) = 'object'
                  THEN (CASE WHEN ` + ignoreTokenArg + `
                             THEN (` + stored + `) - '` + contractsupply.FanOutStampFencingTokenKey + `'
                             ELSE ` + stored + ` END) = ` + seenArg + `
                  ELSE FALSE END)`
}

// fanOutStampSeenJSON encodes the stamp a pass saw at claim for the
// stamp-seen fence. With ignoreToken it encodes a copy without the
// fencing-token key, so the caller's decoded payload is not mutated;
// otherwise it encodes the stamp as seen, token included.
func fanOutStampSeenJSON(seen map[string]any, ignoreToken bool) ([]byte, error) {
	if !ignoreToken {
		return json.Marshal(seen)
	}
	identity := make(map[string]any, len(seen))
	for key, value := range seen {
		if key != contractsupply.FanOutStampFencingTokenKey {
			identity[key] = value
		}
	}
	return json.Marshal(identity)
}
