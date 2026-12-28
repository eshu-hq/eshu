// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import "errors"

// SharedEdgeTargetNotReadyFailureClass classifies a shared-edge batch write
// deferred because one of its runtime targets is not yet in the graph.
const SharedEdgeTargetNotReadyFailureClass = "shared_edge_target_not_ready"

// DeployableUnitEdgeWriteUnverifiedFailureClass classifies a
// deployable_unit_correlation run whose CORRELATES_DEPLOYABLE_UNIT edge write
// reported success but whose edge the post-write verification did not find.
const DeployableUnitEdgeWriteUnverifiedFailureClass = "deployable_unit_edge_write_unverified"

// ErrDeployableUnitEdgeVerificationUnavailable is returned by a
// DeployableUnitEdgeVerifier whose graph executor cannot run read probes.
var ErrDeployableUnitEdgeVerificationUnavailable = errors.New("deployable unit edge verification unavailable: graph executor has no probe capability")

// ErrGenerationSuperseded is the sentinel a writer-side generation fence
// aborts with when the owning generation loses freshness mid-write.
var ErrGenerationSuperseded = errors.New("semantic entity write superseded by a newer generation")
