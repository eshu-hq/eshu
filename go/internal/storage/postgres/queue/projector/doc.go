// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package projector holds the Postgres-backed projector work queue
// (ProjectorQueue): the claim, ack, fail, heartbeat, and reopen statements
// over fact_work_items projector rows, plus the delta-baseline fence, the
// ack journal, the config-state drift trigger hook, the zombie-generation
// heal, and the post-commit generation_active wake a projector Ack owes
// reducer waiters.
//
// The queue is a value over a db.ExecQueryer (see WithDatabase for the
// transaction-swap form tests and in-transaction callers use). Claim paths
// lease-fence on (work_item_id, attempt_count, lease_owner) and retry
// deadlock/serialization conflicts through the shared claim-conflict
// classification in internal/pgshared. This package is the Wave 1A-L3
// (#13538) extraction of the projector_queue_* family out of the parent
// postgres package; it must not import the parent package. It imports the
// reducer queue package (queue/reducer) for the waiting-wake statements an
// activation owes, and internal/pgshared for the helpers both queue
// packages and the root package share.
package projector
