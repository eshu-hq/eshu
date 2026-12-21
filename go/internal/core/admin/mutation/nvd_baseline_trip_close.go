// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
)

// NVDBaselineTripClose is the operator close route for the durable NVD
// baseline trip latch (eshu-hq/eshu#11135),
// POST /api/v0/admin/nvd-baseline-trip/close.
const NVDBaselineTripClose OperationID = "nvd_baseline_trip_close"

// MountNVDBaselineTripClose registers POST
// /api/v0/admin/nvd-baseline-trip/close on mux behind core's
// RequireSharedPrincipal guard, backed by the Postgres admin store core
// itself uses over deps.DB. The handler enforces the six-quiet-hour
// re-enable gate through coordinator/vulnerability.CloseNVDBaselineTrip,
// persists the cleared latch via compare-and-swap on revision, records
// governance audit events through deps.Audit, and emits the closed /
// close_refused transition counter through deps.Instruments. It adds no
// SQL, auth, or telemetry of its own.
//
// A nil mux is an error and registers nothing. A nil deps.DB still mounts
// the route, which then answers core's 503 "admin store not configured"
// before reading the body. Mounting twice on one mux, or on a mux that
// also carries core's full admin Mount, panics in http.ServeMux.
func MountNVDBaselineTripClose(mux *http.ServeMux, deps Deps) error {
	if mux == nil {
		return errors.New("mount nvd baseline trip close: nil mux")
	}
	handler := &query.AdminHandler{
		Store:       query.NewPostgresAdminStore(deps.DB, deps.Instruments),
		Audit:       deps.Audit,
		Instruments: deps.Instruments,
	}
	handler.MountCloseNVDBaselineTrip(mux)
	return nil
}

// nvdBaselineTripCloseGrants is the least-privilege Postgres role manifest
// for POST /api/v0/admin/nvd-baseline-trip/close (#11135): the primary-key
// latch read and the revision-and-time guarded UPDATE that zeroes and shuts
// an eligible open trip. Close never inserts a row (a missing row answers
// nothing_to_close without writing), never deletes, and uses the latch's
// revision compare-and-swap rather than admin_replay_requests. No write
// trigger exists on vulnerability_nvd_baseline_trip_latches; the live proof
// accounts for pg_trigger and checks every unit under force_generic_plan.
var nvdBaselineTripCloseGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "vulnerability_nvd_baseline_trip_latches", Privilege: PrivilegeSelect,
		Columns: []string{
			"baseline_run_id", "consecutive_high", "open", "page",
			"re_enable_eligible", "re_enable_samples", "revision",
			"sampled_at", "soft_quiet_streak",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "vulnerability_nvd_baseline_trip_latches", Privilege: PrivilegeUpdate,
		Columns: []string{
			"consecutive_high", "open", "page", "re_enable_eligible",
			"re_enable_samples", "revision", "sampled_at",
			"soft_quiet_streak", "updated_at",
		},
	},
}
