<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/liveness

`liveness` owns generation-liveness recovery, accepted-generation lookups,
generation fact fetch, scope-generation pair reads, the identity-epoch cache,
and graph endpoint-presence persistence.

## Ownership boundary

- `generation.go` (`GenerationLivenessStore`, `NewGenerationLivenessStore`)
  supersedes orphaned older actives and re-drives wedged active generations.
- `accepted_generation.go` (`NewAcceptedGenerationLookup`,
  `NewAcceptedGenerationPrefetch`, `NewResolutionProducerLookup`) serves
  shared-intent acceptance and resolution-producer lookups.
- `generation_fetch.go` (`ListFactsGeneration`) runs the keyset-chunked
  generation fetch under a per-page statement timeout.
- `generation_pair_facts.go` (`ListFactsByKindForScopeGenerations`) loads one
  fact kind for many scope generations in one query.
- `identity_epoch_cache.go` / `identity_epoch_cache_wait.go`
  (`IdentityEpochCache`, `NewIdentityEpochCache`, `IdentityFactSource`) cache
  the active identity-fact set behind an epoch probe supplied by the caller.
- `graph_endpoint_presence.go` (`GraphEndpointPresenceStore`,
  `NewGraphEndpointPresenceStore`) writes uid-exact endpoint presence.

Root `FactStore` keeps thin forwarding methods for generation fetch and pair
reads, and holds `*liveness.IdentityEpochCache` when constructed with
`NewFactStoreWithIdentityCache`.

## Dependencies

Depends on `db`, `intents`, `containerimage`, `internal/pgshared`, `facts`,
and shared-intent / cross-repo contracts. Never imports parent
`storage/postgres`.

## Telemetry

`IdentityEpochCache` records `eshu_dp_identity_cache_*` hit, miss, reload,
passthrough, flight-waiter, load-retry, reload-duration, and probe-duration
series. Generation liveness, pair reads, and endpoint presence emit no
standalone metrics of their own; callers wrap the database handle with
`InstrumentedDB`.
