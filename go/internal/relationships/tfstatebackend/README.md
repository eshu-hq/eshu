# tfstatebackend

Resolver that joins a Terraform state snapshot to the config repo commit
that declared its backend.

Implements the prerequisite join for Terraform state/config drift correlation.
The current operator-facing contract lives in
`docs/public/reference/relationship-mapping.md`.
The PostgresTerraformBackendQuery adapter
(`go/internal/storage/postgres/tfstate/backend_canonical.go`) into
`cmd/reducer/main.go`; the resolver runs against real parser facts in
production.

## Pipeline position

```mermaid
flowchart LR
    S[state_snapshot scope facts] -->|backend_kind, locator_hash| R[ResolveConfigCommitForBackend]
    C[terraform_backends parser facts] -->|emit| R
    R --> A[CommitAnchor]
    A --> D[TerraformConfigStateDriftHandler]
```

## Exported surface

- `Resolver` (`resolver.go:62`) — holds the canonical-row query port and
  exposes `ResolveConfigCommitForBackend`.
- `NewResolver(query)` (`resolver.go:73`) — constructor; nil query is
  permitted and yields a "no owner" resolver useful before the storage
  adapter is wired.
- `Resolver.ResolveConfigCommitForBackend(ctx, backendKind, locatorHash)`
  (`resolver.go:103`) — returns the latest sealed config snapshot owning
  the backend, or one of two typed errors.
- `TerraformBackendQuery` (`resolver.go:51`) — the narrow port the
  resolver depends on; implementations expose
  `ListTerraformBackendsByLocator`.
- `TerraformBackendRow` (`resolver.go`) — one sealed config-side row,
  including `BackendUID` and `BackendRelativePath` when uniquely resolved
  within the commit.
- `CommitAnchor` (`resolver.go`) — the resolver output: repo id, scope id,
  commit hash, observed-at timestamp, `LocatorDefaulted`, `BackendUID`
  (cleared if duplicate backend blocks share the locator within the winning
  commit), and `BackendRelativePath`, the repo-relative config file that
  declared the winning backend (cleared under the same uniqueness rule as
  `BackendUID`). Consumers use it to scope module-call resolution to the
  owning stack directory in multi-environment monorepos.
- `ErrNoConfigRepoOwnsBackend` (`resolver.go:80`) — operator-owned
  state; classifier must not run.
- `ErrAmbiguousBackendOwner` (`resolver.go:87`) — more than one repo
  claims the join key; drift candidate must be rejected as
  `structural_mismatch`.
- `MatchStateKeyOwners(req, owners)` (`state_key.go`) — the
  `terraform_remote_state` ownership rule: drop the
  consumer's own repo, take owners whose literal bucket and key equal the
  request's first (`StateKeyModeExactLocator`), else owners of the same
  `(backend_kind, key)` where either bucket is not a literal
  (`StateKeyModeUniqueKeyFallback`), using optional reader bucket, account,
  and environment context (`ReaderBucket`, `ReaderAccount`,
  `ReaderEnvironment`) to disambiguate shared keys across environments when
  all excluded competitors are provably distinct. Two literal buckets that
  disagree never match; 2+ indistinguishable repos return
  `*AmbiguousBackendOwnerError`.
- `Resolver.ResolveStateKeyOwners(ctx, reqs)` (`state_key.go`) — batches
  the requests into one `StateKeyBackendQuery.ListTerraformBackendsByStateKeys`
  read and applies `MatchStateKeyOwners`. A query port without that optional
  read resolves every request to `ErrNoConfigRepoOwnsBackend`.
- `StateKeyBackendQuery`, `BackendStateKey`, `StateKeyOwner`,
  `StateKeyRequest`, `StateKeyResolution`, `StateKeyResolutionMode`
  (`state_key.go`) — the port and value types for that rule.

## Selection rule

"Latest" = highest `CommitObservedAt`. Ties break by `CommitID`
lexicographic ascending. The rule is deterministic and part of the current
relationship-mapping contract.

## Known limitations (v1)

- Single config repo per `(backend_kind, locator_hash)`. Multi-owner
  resolution requires architecture-owner approval and a current reference-doc
  update before implementation.
- No support for state files that were never committed to a repo
  (operator-managed buckets). The resolver returns
  `ErrNoConfigRepoOwnsBackend` in this case.
- No cross-repo dependency resolution (state in repo A, modules in
  repo B). The terraform_backends parser fact must live in the same
  repo as the state.
- A `local` backend candidate requires the repository checkout root
  (`repository` fact's `local_path`) to build a matching absolute locator; a
  repo generation without that fact yields no candidate for its local
  backends (recorded honestly as "no owner", not a guessed locator).

## Related packages

- `tfstatebackend/canonicalwriter` (`go/internal/relationships/tfstatebackend/canonicalwriter`)
  adapts `Resolver.ResolveConfigCommitForBackend` for the canonical writer's
  `MATCHES_STATE` edge scoping (`internal/storage/cypher`'s
  `TerraformStateOwnershipResolver` port), classifying a result into
  `projector.TerraformStateOwnershipOutcome` (Resolved / TransientFailure /
  NoOwner / AmbiguousOwner) rather than the bare `(string, bool)` this package
  itself returns. It lives in a separate package specifically because
  `internal/projector` (owner of that outcome type) already transitively
  imports this package, so this package cannot import `projector` back
  without a cycle. See that package's own README for the full rationale and
  for the AmbiguousOwner eventual-consistency caveat (this package's ambiguity
  detection depends on every claimant repo's `active_generation_id` having
  converged; a backend mid-migration between two repos can transiently
  resolve as ambiguous purely because ingestion hasn't caught up yet, not
  because ownership is genuinely contested).

## Implementation status

The resolver groups, sorts, and selects from the rows returned by an
injected `TerraformBackendQuery`. The query implementation is the
caller's responsibility — the resolver does not own a backend adapter.

The production adapter is the PostgresTerraformBackendQuery type in
`go/internal/storage/postgres/tfstate/backend_canonical.go`. It reads
sealed `terraform_backends` parser facts and recomputes each row's safe
locator hash with `terraformstate.ScopeLocatorHash` (the version-agnostic
hash — using `terraformstate.LocatorHash` here was's bug) so the
join key matches the state-side collector emission. It derives an `s3`
candidate from bucket/key/region, and a `local` candidate from the backend
block's `path` attribute — applying Terraform's own default,
`terraform.tfstate` relative to the root module directory, when the
attribute is absent — via
`terraformstate.EvaluateBackendConfig`. `cmd/reducer/main.go` wires the
adapter into the reducer's default handlers (TerraformBackendResolver
field on the DefaultHandlers struct).
