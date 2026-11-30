// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// RecoverGenerations is the wedged-generation recovery (eshu-hq/eshu-api#327),
// POST /api/v0/admin/recover-generations.
const RecoverGenerations OperationID = "recover_generations"

// MountRecoverGenerations registers POST /api/v0/admin/recover-generations on
// mux behind core's RequireSharedPrincipal guard, backed by the recovery port
// (query.NewCoreAdminRecovery) and the Postgres admin store core itself uses,
// both over deps.DB. The handler claims the body idempotency_key on the
// shared admin_replay_requests ledger, runs core's refinalize transaction,
// then records the outcome. deps.Audit and deps.Instruments reach the handler
// and the stores as in core. It adds no SQL, auth, or telemetry of its own,
// and no drain or fence budget: core's defaults apply.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts the
// route, which then answers core's 503 "recovery handler not configured".
// Mounting twice on one mux, or on a mux that also carries core's full admin
// Mount, panics in http.ServeMux.
func MountRecoverGenerations(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount recover-generations: nil mux")
	}
	port, err := query.NewCoreAdminRecovery(deps.DB, deps.Instruments)
	if err != nil {
		return fmt.Errorf("mount recover-generations: %w", err)
	}
	handler := &query.AdminHandler{
		Recovery:    port,
		Store:       query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:       deps.Audit,
		Instruments: deps.Instruments,
	}
	handler.MountRecoverGenerations(mux)
	return nil
}

// recoverGenerationsGrants is refinalize's manifest plus the shared ledger
// rows: the handler claims the key before the transaction and finalizes it
// after, as separate statements. A key replay or reopen used answers 409.
var recoverGenerationsGrants = slices.Concat(refinalizeGrants, replayLedgerGrants)
