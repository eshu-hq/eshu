// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reverse implements shared start-anchor resolution, DNS target
// resolution, edge traversal across ROUTES_TO and IN_ZONE, and structured
// reverse-provenance synthesis (provisioning_repo, build_repo,
// consuming_workloads) for the impact investigation and resource-to-code
// routes (#12222, #12461). ResolveTraceStartAnchor applies bounded timeouts
// and scoped grant filtering before ambiguity detection so broad or ambiguous
// selectors fail fast with 409 Conflict across all supported labels.
// DNS target and reverse provenance lists are bounded at
// ProvenanceFetchCeiling rows; paged callers withhold continuations at or past
// that offset. The cloud-consumer and derived-build reads
// (LoadCloudEvidence) are bounded by the caller's limit with the scoped grant
// bound in Cypher before that limit.
package reverse
