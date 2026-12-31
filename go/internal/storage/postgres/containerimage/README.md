<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/containerimage

Postgres persistence, schema guards, reopen-epoch probing, and running-image
producer/scanner stores for the container-image identity domain.

## Ownership

- `scope_state.go` (`ContainerImageIdentityScopeStateStore`): reads the
  generation activation epoch fencing one reducer evidence pass against
  activation ABA.
- `held_support.go` (`ContainerImageIdentityHeldSupportStore`): reads bounded
  prior support authority for held image references from the active typed set
  or active-generation legacy facts.
- `claimed_execer.go` (`ContainerImageIdentityClaimedExecer`): runs
  exact-claim statements and the two-statement digest-v3 support-set publish
  transaction.
- `beginner.go` (`ContainerImageIdentityBeginner`): adapts `db.Beginner` to
  the reducer identity writer's transaction contract.
- `cutover.go` (`ContainerImageIdentityCutoverStore`), `schema_cutover.go`
  (`CutoverSchemaSQL`), and `schema_claim_epoch.go`: own the
  `container_image_identity_cutovers` completion marker, legacy cleanup probe,
  claim-epoch advancement trigger, and cutover guard triggers.
- `reopen_gate.go` (`ProbeIdentityEpoch`, `QueryIdentityEpoch`,
  `LoadIdentityFactsWithEpochSnapshot`, `ProbeContainerIdentityEpoch`,
  `IdentitySnapshotProbeError`): implement the fleet-wide identity epoch probe
  and repeatable-read streaming snapshot helper used by root `FactStore` and
  `IdentityEpochCache`.
- `support_fact_loader.go`: binds the canonical support fact namespace prefix,
  bounded support query, cursor parser/comparator, and distinct-stream
  combiner from `facts/active`.
- `running_image_source_store.go` (`RunningImageSourceStore`,
  `RunningImageManifestSHA256`): calls the protected
  `eshu_security.start_running_image_collection_v1/v2`,
  `stage_running_image_page_v1`, and
  `publish_running_image_generation_v1/v2` transactions.
- `scanner_running_images.go` (`ListRunningScannerImageFactsPage`): reads
  bounded active running-image runtime facts from enabled producers.

## Dependencies

Depends on `array`, `db`, `facts/active`, `facts/payload`, `internal/pgshared`,
`contract/domain`, `contract/oci/identity`, `facts`, and `workflow/vulnconfig`.
Never imports root `storage/postgres`.

## Telemetry

This leaf package executes SQL through the caller-supplied `db.Queryer`,
`db.ExecQueryer`, `db.Beginner`, and `db.LSNFencedReader` handles (wrapped with
`InstrumentedDB` in runtime wiring). Probe duration and cache/reopen counters
are recorded by root `IdentityEpochCache`, `FactStore`, and the reducer
handler.
