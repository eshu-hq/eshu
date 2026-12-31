<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/ingestion/activation

Pure producer-activation dependency-index SQL builders, OCI/drift/config-leg
reopen listing derivations, and domain-family partition-pruning predicates.

## Ownership

- `ProducerEvidenceExistsQuery`, `ProducerOwedOCIKeysQuery`,
  `ProducerOwedDriftARNsQuery`, and `ListProducerOwedConfigKinds` probe owed
  producer generations for OCI, Terraform state, and Terraform config linkage.
- `ListProducerDependentOCIItemsQuery`, `ListProducerDependentDriftItemsQuery`,
  and `ListProducerDependentDriftItemsByConfigQuery` derive directly from
  `backfill.ListSucceededReducerWorkItemsByDomainQuery` via
  `targeted.DeriveQueryAtMarker`.

## Dependencies

Depends on `backfill`, `backfill/targeted`, `db`, `facts/active`, and
`internal/pgshared`. Never imports `storage/postgres` root or
`storage/postgres/ingestion`.

## Telemetry

This leaf emits no telemetry directly; its callers record probe budgets and
reopened counts.

## Gotchas / invariants

- `ProducerEvidenceFactKindListSQL` and `ProducerDomainFamilyPredicateSQL`
  must stay derived from `ProducerEvidenceCoreSQL` and `pgshared.DomainFamiliesForFactKinds`
  rather than hand-copied kind/family lists.
