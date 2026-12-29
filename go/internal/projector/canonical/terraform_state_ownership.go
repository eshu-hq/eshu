// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import contractcanonical "github.com/eshu-hq/eshu/go/internal/contract/canonical"

// TerraformStateOwnershipOutcome classifies how a Terraform state resource's
// backend-ownership resolution concluded THIS materialization cycle (#5623 P1
// review, second finding). It exists because collapsing every non-resolved
// case into a single "not resolved" signal (OwningRepoID == "") makes it
// impossible for a downstream consumer -- specifically
// go/internal/storage/cypher's terraformStateMatchesConfigEdgeRetractStatements
// -- to tell a TRANSIENT resolution failure (an ordinary Postgres timeout or
// pool exhaustion; we simply don't know this cycle, so any existing
// MATCHES_STATE edge must be left alone) apart from an AUTHORITATIVE "not
// uniquely owned" answer (no config repo declares this backend, or more than
// one does; we DO know this cycle, and any existing MATCHES_STATE edge must
// be retracted because it may point at a repo that no longer -- or never
// uniquely -- owns this backend).
//
// The zero value (TerraformStateOwnershipTransientFailure) is the safe
// default: a row that never reaches a resolver at all (no
// TerraformStateOwnershipResolver wired, or the row's backend identity is
// blank) carries this value without any code needing to set it explicitly,
// and every consumer treats it exactly like a genuine transient resolver
// error -- preserve, never retract, never guess.
type TerraformStateOwnershipOutcome = contractcanonical.TerraformStateOwnershipOutcome

const (
	// TerraformStateOwnershipTransientFailure preserves existing edges after a transient resolution failure.
	TerraformStateOwnershipTransientFailure = contractcanonical.TerraformStateOwnershipTransientFailure
	// TerraformStateOwnershipResolved marks a state resource with a uniquely resolved owning repo.
	TerraformStateOwnershipResolved = contractcanonical.TerraformStateOwnershipResolved
	// TerraformStateOwnershipNoOwner marks a state resource with no owning config repo.
	TerraformStateOwnershipNoOwner = contractcanonical.TerraformStateOwnershipNoOwner
	// TerraformStateOwnershipAmbiguousOwner marks a state resource claimed by more than one repo.
	TerraformStateOwnershipAmbiguousOwner = contractcanonical.TerraformStateOwnershipAmbiguousOwner
)
