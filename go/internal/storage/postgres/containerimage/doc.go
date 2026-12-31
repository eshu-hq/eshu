// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package containerimage owns Postgres persistence, schema DDL, and epoch
// probing for container-image identity publication, cutover fencing, held
// prior supports, scope activation state, running-image typed source staging,
// and running-scanner image fact reads:
//
//   - [ContainerImageIdentityScopeStateStore] reads the generation activation
//     epoch from `container_image_identity_scope_state`, returning
//     `reducercontract.ErrContainerImageIdentityGenerationNotActive` when the
//     generation is not yet active or has been superseded.
//   - [ContainerImageIdentityHeldSupportStore] loads bounded prior supports
//     for held image references from the active typed support set or from
//     active-generation legacy facts prior to first digest-v3 publication.
//   - [ContainerImageIdentityClaimedExecer] executes exact-claim statements
//     and the two-statement digest-v3 support-set publish transaction.
//   - [ContainerImageIdentityBeginner] adapts `db.Beginner` into the reducer
//     identity writer's transaction surface.
//   - [ContainerImageIdentityCutoverStore] and [CutoverSchemaSQL] own the
//     `container_image_identity_cutovers` completion marker, claim-epoch
//     advancement trigger, and legacy-cleanup probe.
//   - [ProbeIdentityEpoch], [LoadIdentityFactsWithEpochSnapshot], and
//     [ProbeContainerIdentityEpoch] serve the fleet-wide identity reopen gate
//     and single-snapshot streaming identity reads.
//   - [RunningImageSourceStore] and [RunningImageManifestSHA256] drive the
//     protected `eshu_security.*_running_image_*` producer staging transactions.
//   - [ListRunningScannerImageFactsPage] pages active running-image runtime
//     evidence from enabled producers.
//
// This package never imports root `storage/postgres`.
package containerimage
