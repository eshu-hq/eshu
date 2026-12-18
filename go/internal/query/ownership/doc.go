// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ownership serves POST /api/v0/ownership/resolve, the bounded batch
// resource-to-repository-and-CODEOWNERS resolution endpoint (issue #12463).
//
// Callers submit 1..100 resource selectors (ARNs, CloudResource or
// OciRegistryRepository UIDs, resource IDs, names, or repository selectors)
// and receive deterministic per-item results in input order. Optional limit
// (1..100, default 100) and offset (>= 0) page the validated selector list;
// results, counts, and pagination describe the returned page. Exact ownership
// provenance (Terraform state match, Terraform state backend, Terraform state
// ARN fallback, owning_repo_id, BUILT_FROM, exact service-catalog
// correlation, direct repository selector) strictly outranks derived ownership
// (DERIVED_OWNED_BY and derived service-catalog correlation). Ties at the
// winning tier fail closed as ambiguous with sorted, bounded candidates (at
// most 10) and never fall through to lower tiers. The Terraform state ARN
// fallback (Leg 1b, issue #12977) resolves only unanchored ARN selectors
// through the active-state ARN index plus backend ownership, and only when
// both fallback stores are wired.
//
// A selector that matches more than one distinct physical resource (for
// example the same bare name in two AWS accounts) is never collapsed by
// repository: it returns ambiguous with reason ambiguous_resource_selector and
// one sorted, bounded candidate per resource and winning-tier owner, even when
// every resource shares one owning repository or some resources are unowned.
// Scoped callers count only resources with a granted owner.
//
// Scoped personal-token grants are enforced fail-closed before ambiguity
// detection and before CODEOWNERS or service-catalog hydration. Empty grants
// return immediately with zero backend reads (TruthBasisNoBackendRead), and
// resources that only link to ungranted repositories omit resource and
// repository metadata to prevent cross-tenant existence oracles.
package ownership
