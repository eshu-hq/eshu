# Projection runtime

## Purpose

Drive one projection of one scope generation end to end: admit the facts,
build the canonical materialization and the content records, write them
through the injected writers, publish the graph-projection phase checkpoints,
and collect the reducer intents the downstream queue consumes.

## Ownership boundary

This package owns projection sequencing and the writer contracts. It does not
own row shape (`../canonical`), typed decoding or quarantine classification
(`../decode`), per-family stage reduction (`../stage`), or failure
classification (`../failure`). It does not own the work queue, the claim or
the lease — `internal/projector` itself owns the service loop that calls this
package.

## Exported surface

- `Runtime` — the unit of work, carrying the writers and the identity locker.
- `Result` — what one projection reports back to the service loop.
- `DeltaProjectionContext`, `WithDeltaProjectionContext`,
  `DeltaProjectionContextFrom` — per-run delta projection metadata (`Mode` and
  authorized prior chain `BaseGenerationIDs`) passed through `context.Context`
  from `FactStore.LoadProjectionFacts` into `Runtime.Project`.
- `ReducerIntent`, `ReducerIntentWriter`, `IntentResult` — the reducer-intent
  vocabulary the queue consumes.
- `CanonicalWriter`, `PackageRegistryIdentityLocker` — the injected
  collaborator interfaces.
- `BuildContentRecord`, `BuildContentEntityRecord`, `BuildReducerIntent` — the
  record builders the per-family stages call.

`BuildContentRecord` preserves `content_body` exactly, and
`BuildContentEntityRecord` preserves `source_cache` exactly. Path, entity type,
and name aliases still use trimmed identity text. The Postgres writer receives
the original source bytes, including blank source and trailing newlines.

`appendScopeGenerationReducerIntents` (`scope_generation_intents.go`) calls
58 distinct reducer-intent builder probes over one shared fact index;
`documentedReducerIntentProbeCount` pins that count and
`TestReducerIntentProbeCountMatchesDocumentedCount` fails when the source and
this prose drift. eshu-hq/eshu#12262 added the documentation materialization,
work-item read-model, and GCP IAM binding read-model builders (55 to 58).

## Four behaviors worth knowing before changing anything here

**Admission runs before any writer.** A fact whose schema version the
projector does not support, or whose `generation_id` does not match the
generation under projection, fails the whole projection. It is never written
partially: a half-written generation is wrong graph truth, which the
repository's accuracy rule ranks above throughput. The one widening is a delta
projected over its #7797 union base (#8779): when the generation names
`DeltaUnionBaseGenerationID`, that root base's rows and every verified prior
chain link in `DeltaProjectionContext.BaseGenerationIDs` (`[F, D1, ..., D(k-1)]`)
are admitted too. They feed canonical and content materialization, but reducer
intents (per-fact and scope-generation) derive only from the delta's own facts,
and a union whose own facts carry no `delta_generation` repository fact is
refused.

**Zero-entity modified files still reap stale entities.** Before calling
`ContentWriter.Write`, `buildProjection` marks `PurgeEntities = true` on every
non-deleted `content.Record` whose path has zero non-deleted emitted entities.
That lets steady-state delta fast-path writes remove stale `content_entities`
when all functions or declarations are deleted from a modified file, without
changing non-projector `ContentWriter` callers.

**Payloads are borrowed, not cloned.** Projection reads the caller's fact
payloads in place. Mutating one corrupts the caller's facts and the replay
comparison that reads them afterwards, so `TestBuildProjectionDoesNotMutateInputFactPayloads`
pins it and `BenchmarkProjectionCloneRemovalProof` measures what the borrow
buys.

**Package-registry identity writes are bracketed by a lock.** Concurrent
projections of different scopes share the package identity keyspace;
`PackageRegistryIdentityLocker` is what keeps them from interleaving on it.
Removing the bracket is a concurrency defect, not an optimization.

**A full snapshot is what lets the content writer delete.** `buildProjection`
sets `content.Materialization.FullSnapshot` only for a repository-scoped
generation that is not a delta (by the generation flag and by the repository
fact's `delta_generation`, the marker `canonical.BuildMaterialization` reads)
and that carries the repository fact. The writer then removes every stored path
the snapshot lacks, so loosening any of those conditions can delete a
repository's content: a terraform-state scope carries `repo_id` and no file
facts. `TestBuildProjectionMarksContentFullSnapshot` pins each case.

See `doc.go` for the full godoc contract.
