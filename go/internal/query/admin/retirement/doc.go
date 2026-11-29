// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package retirement holds the operator-driven repository retirement
// trigger (issue #8602): the admin POST /api/v0/admin/repository-retirements
// route and the Trigger that runs mark, fence, and purge in the designed
// order. The tombstone store, the phase-1 fence, and the narrowed purge live
// in storage/postgres (#7766 foundation); this package owns only the operator
// sequencing, the outcome telemetry, and the audit events, so the trigger is
// the single production caller of RetirementFencer and RetirementPurger.
//
// Handler.Mount registers the route unguarded for core, which authorizes it
// through its middleware route policy. A host without that policy calls
// Handler.MountRetireRepository instead, which wraps the route in
// admin.RequireSharedPrincipal (503 with no auth context, 403 for any
// principal but the shared all-scopes one). Never call Mount and
// MountRetireRepository on one mux: the duplicate pattern panics.
package retirement
