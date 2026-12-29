// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import cloudjoincontract "github.com/eshu-hq/eshu/go/internal/contract/cloud/join"

// DefaultECSTfstateLookupCap bounds the active terraform_state_resource scan
// when reading applied ECS service state rows across scopes.
const DefaultECSTfstateLookupCap = cloudjoincontract.DefaultECSTfstateLookupCap

// ECSTfstateClaim is one applied-state claim for an aws_ecs_service read from
// an active terraform_state_resource fact generation.
type ECSTfstateClaim = cloudjoincontract.ECSTfstateClaim

// ECSTfstateResult is a bounded active terraform_state_resource lookup result.
type ECSTfstateResult = cloudjoincontract.ECSTfstateResult

// ECSTfstateLookup lists active-generation terraform_state_resource claims
// matching the requested aws_ecs_service names.
type ECSTfstateLookup = cloudjoincontract.ECSTfstateLookup
