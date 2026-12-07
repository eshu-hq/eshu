# apilib/admin — Proof-Read Family

The admin proof reads served from fixture stores by the external proof
consumer (Refs eshu-hq/eshu-api#456).

Every query body is strictly decoded: an unknown field answers 400 naming
the field and trailing data after the request object answers 400, so a misspelled
narrowing field can never silently widen a query (#11766).

Layout:

- `types.go` — the 7-method `ReadStore` port (`ListWorkItems`,
  `ListDeadLetterWorkItems`, `ListReducerInputInvalidFacts`,
  `ListChangedSincePoisonedLinks`, `ListReplayEvents`, `ListDecisions`,
  `ListEvidence`) with row/filter types. This file is the single
  definition site: core aliases these types (`type X =
  apilibadmin.X`), so a core store satisfies this interface; keep
  signatures identical on both sides.
- `tuning.go` — the static tuning handler: pinned `v0` /
  `not_applicable` constants, body byte-identical to the core
  constants.
- `workitems.go` — the work-items query handler plus slice conversion:
  limit default 100 with trims, `{count, items}` with exact
  field/RFC3339/pointer-omission parity, optional store-error hook for
  fence verdicts.
- `mount.go` — `MountProofReads(mux, store, opts)`: per-family mounts
  only, no credentials taken.
- `deadletters.go`, `decisions.go`, `inputinvalid.go`,
  `poisonedlinks.go`, `replayevents.go` — the five B-query handlers
  (`ServeDeadLettersQuery`, `ServeDecisionsQuery` with the
  `ListEvidence` join, `ServeInputInvalidFactsQuery`,
  `ServePoisonedLinksQuery`, `ServeReplayEventsQuery`): same contract
  as the work-items query (nil store 503, bad JSON 400, limit default
  100 with trims, fixed 500, 499 client-cancel, fence hook first),
  with core key/RFC3339 parity. Required-selector 400s
  (`repository_id`/`source_run_id`, `scope_id`/`generation_id`,
  `status`) mirror core validation.
- `bqueries_mount.go` — one `Mount*` per B-query family
  (`MountCollectorFailuresQuery` and `MountAcknowledgementsQuery`
  included; the caller wraps both in its admin auth chain). These stay out
  of `MountProofReads` until the core `OmitProofReads` surface covers
  them, so one mux never answers a route twice.
- `maintenance.go` — the reindex-progress read
  (`ServeReindexProgress` over the read-only `MaintenanceStore` port):
  fleet watermark plus per-scope effective watermarks with core
  classification/rendering parity (`complete` only when nothing is
  pending or never-seen, unfinished scopes first, at most 10 samples).
- `deltaunion.go` — the read-only delta-union completeness check
  (`ServeDeltaUnionCompleteness` over the synchronous
  `DeltaUnionStore` port): explicit scope filter required, 500-scope
  cap with the narrow-the-filter text, graph outages answered as a
  fixed local 500 (never a partial `complete`), never repairs. A
  conforming ACTIVE source also bounds its fact rows in SQL (#11734,
  semantics step 5 in `deltaunion_check.go`) and refuses past its cap
  with `DeltaUnionCapError` (unit `fact rows`) instead of truncating.
- `deltaunion_check.go` / `deltaunion_expectations.go` /
  `deltaunion_graphverdict.go` — the checker itself behind
  `DeltaUnionStore`: `DeltaUnionCompletenessChecker` over the narrow
  `DeltaUnionActiveSource` (ACTIVE snapshot; documented semantics, no
  exported SQL) and `DeltaUnionGraphRunner` ports, the exported
  anchored `DeltaUnionGraphFilesCypher`, the expectation assembly and
  comparison functions, and `DeltaUnionGraphErrorHandler`, the non-nil
  hook that reproduces the core graph verdicts. Core delegates here,
  so there is one implementation.
- `terminalfailures.go` — the two collector terminal-failure reads
  (`ServeCollectorFailuresQuery`, `ServeAcknowledgementsQuery`, plus
  the `...Gated` variants taking an `AdminGate`) over the read-only
  `TerminalFailureReadStore` port (`ListTerminalFailures`,
  `ListTerminalFailureAcks`; no `ResolveTarget`/`Acknowledge`). The
  filter/row/page types are defined here and aliased by
  `storage/postgres`, so core's `TerminalFailureAckStore` satisfies the
  port. The port returns bounded failure classes only: the instance
  window, the shared resolved/cover predicates, and the
  extension-hosted class bounding stay in the store, so no raw
  `collector_instances.configuration` crosses it (eshu-hq/eshu#11664).
  Core keeps its all-scopes 403 rule as the gate, run after the body
  decodes exactly where core answered it.
- `MountReindexProgress` / `MountDeltaUnionCompleteness` (in
  `bqueries_mount.go`) — one `Mount*` per maintenance/graph family.
  These stay out of `MountProofReads` like the B-query mounts, so one
  mux never answers a route twice.
