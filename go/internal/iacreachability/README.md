# IAC Reachability

## Purpose

`iacreachability` classifies Terraform modules, Helm charts, Ansible roles,
Kustomize overlays, and Docker Compose services as used, unused, or ambiguous
from bounded repository content evidence. It powers the cleanup-truth surface
that flags IaC artifacts operators may be able to remove.

The package consumes file content already shaped by upstream collectors. It
does not read repositories, render templates, or write graph nodes.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["Collector-indexed\nfile content"] --> B["AnalyzeContext\n(analyzer.go, references.go, compose.go)"]
  B --> C["[]Row\nReachability + Finding"]
  C --> D["CleanupRows\noperator filter"]
  D --> E["Cleanup-truth handler\neshu-api"]
```

`AnalyzeContext` is called from `MaterializeIaCReachability` in
`internal/storage/postgres` after pre-filtering candidate files with
`RelevantFile`.
`StreamAnalyzer` is used by the dead-IaC content fallback (moved to `eshu-api`)
to classify batched file loads without retaining raw `File.Content` strings
across batches.

## Internal flow

```mermaid
flowchart TB
  A["AnalyzeContext\nfilesByRepo + Options"] --> B["discoverArtifacts\nterraform modules\nhelm charts\nansible roles\nkustomize overlays\ncompose services"]
  A --> C["buildReferenceIndex\nrecordTerraformReferences\nrecordHelmReferences\nrecordAnsibleReferences\ncollectKustomizeFile + resolveKustomizeReachability\nrecordComposeReferences"]
  B --> D["artifact slice"]
  C --> E["referenceIndex\nused + ambiguous maps"]
  D & E --> F{"artifact in used?"}
  F -- yes --> G["Row: ReachabilityUsed\nFindingInUse\nconfidence 0.99"]
  F -- no: in ambiguous? --> H["Row: ReachabilityAmbiguous\nFindingAmbiguousDynamic\nconfidence 0.40"]
  F -- no: neither --> I["Row: ReachabilityUnused\nFindingCandidateDead\nconfidence 0.75"]
  G & H & I --> J["sort by ID\n[]Row"]
```

## Lifecycle / workflow

`AnalyzeContext` receives a `context.Context`, `filesByRepo` — a
`map[string][]File` keyed by repository ID — and an `Options` that carries a
`Families` filter and `IncludeAmbiguous` flag. It polls `ctx.Err()` across
artifact discovery, reference indexing, and row classification and returns
`nil, ctx.Err()` promptly if the context is canceled or expires.

Artifact discovery (`discoverArtifacts`) walks every file path looking for
structural signals: a `modules/<name>/` directory segment means a Terraform
module artifact, a `charts/<name>/Chart.yaml` path means a Helm chart, a
`roles/<name>/tasks/` path means an Ansible role, a `kustomization.yaml` or
`kustomization.yml` file means a Kustomize overlay, and a parsed
`compose.yaml` / `docker-compose.yaml` service block means a Compose service.

Reference indexing (`buildReferenceIndex`) scans every file's content and
populates two maps inside `referenceIndex`: `used` (statically resolvable
references) and `ambiguous` (references containing template expressions that
cannot be resolved without a renderer). Compose service detection also examines
shell-like content for `docker compose <subcommand> <service>` invocations.

Each artifact is then matched: if its key appears in `used`, it becomes
`ReachabilityUsed` with `FindingInUse` at confidence 0.99. If it appears only
in `ambiguous`, it becomes `ReachabilityAmbiguous` with
`FindingAmbiguousDynamic` at confidence 0.40 and is included only when
`Options.IncludeAmbiguous` is true. Otherwise it becomes `ReachabilityUnused`
with `FindingCandidateDead` at confidence 0.75. Output rows are sorted by `ID`
for deterministic output.

`CleanupRows` is the operator-facing filter that returns only `ReachabilityUnused`
rows and optionally `ReachabilityAmbiguous` rows, sorted by `ID`.

## Exported surface

- `AnalyzeContext(ctx, filesByRepo, opts)` — context-aware entry: discover
  artifacts and classify each by reachability, returning `ctx.Err()` on
  cancellation (`analyzer.go`)
- `NewStreamAnalyzer(opts)` / `StreamAnalyzer` (`DiscoverPath`,
  `DiscoverComposeFile`, `AddFile`, `Finalize`) and `IsComposePath(relativePath)`
  — incremental batch analyzer producing identical `[]Row` to `AnalyzeContext`
  without retaining file content strings (`stream.go`)
- `CleanupRows(rows, includeAmbiguous)` — filter to unused and optionally
  ambiguous rows for operator review (`analyzer.go`)
- `FamilyFilter(families)` — normalize a family list into the
  `Options.Families` map (`analyzer.go`)
- `RelevantFile(relativePath)` — cheap pre-filter: returns true for `.tf`,
  `.hcl`, `.yaml`, `.yml`, and Jenkinsfile paths (`analyzer.go`)
- `Reachability` — string enum: `ReachabilityUsed`, `ReachabilityUnused`,
  `ReachabilityAmbiguous` (`analyzer.go`)
- `Finding` — string enum: `FindingInUse`, `FindingCandidateDead`,
  `FindingAmbiguousDynamic` (`analyzer.go`)
- `File` — bounded content input: `RepoID`, `RelativePath`, `Content`
  (`analyzer.go`)
- `Options` — analyzer scope control: `Families` filter map, `IncludeAmbiguous`
  flag, and optional `Repos map[string]RepoMetadata` for cross-repo URL/slug
  matching (`analyzer.go`)
- `RepoMetadata` — optional repository identity metadata (`Name`, `RepoSlug`,
  `RemoteURL`) for matching ArgoCD `repoURL` values (`analyzer.go`)
- `NeedsRepoMetadata(filesByRepo)` — reports whether any YAML file contains an
  ArgoCD `Application`/`ApplicationSet` carrying a non-empty `repoURL` or a
  `kustomization.yaml`/`.yml` carrying a cross-repo reference
  (`kustomize_argocd_extract.go`)
- `Row` — one IaC artifact classification result: `ID`, `Family`, `RepoID`,
  `ArtifactPath`, `ArtifactName`, `Reachability`, `Finding`, `Confidence`,
  `Evidence`, `Limitations` (`analyzer.go`)

## Dependencies

- `gopkg.in/yaml.v3` — Compose document parsing in `compose.go` and
  Kustomize / ArgoCD document parsing in `kustomize_extract.go` and
  `kustomize_argocd_extract.go`. This is the only external dependency.

No ESHU-internal packages are imported.

## Telemetry

This package does not emit metrics, spans, or structured logs. The
cleanup-truth handler (moved to `eshu-api`) and `MaterializeIaCReachability`
in `internal/storage/postgres` own call-site instrumentation.

## Operational notes

- Confidence values are fixed by design: 0.99 for `in_use`, 0.75 for
  `candidate_dead_iac`, 0.40 for `ambiguous_dynamic_reference`. These values
  affect operator ranking and must not be changed without understanding the
  downstream sort order in the cleanup-truth surface.
- `RelevantFile` is the cheap pre-filter callers must run before populating
  `filesByRepo`. Files outside the supported extension list are silently
  ignored by the internal extractor predicates, but passing them in wastes
  allocation and parse time.
- Ambiguity is the signal that a template expression exists that the static
  analyzer cannot resolve — not that the artifact is probably unused. Operators
  should obtain renderer or runtime evidence before acting on ambiguous rows.
- Compose service detection (`compose.go`) reads `services:` keys from YAML
  and also examines shell-like content for `docker compose <subcommand>
  <service>` invocations. A Compose service is only classified as `in_use`
  when an invocation explicitly names it after a recognized subcommand such
  as `up`, `run`, or `start`.
- Output rows are sorted by `Row.ID` (`family:repoID:path`) for deterministic
  diffs in tests and stable HTTP responses.

## Extension points

- **Add a new artifact family** → add a discovery function following the
  pattern of `terraformModuleArtifact` or `helmChartArtifact`, add a
  reference recorder following `recordTerraformReferences`, wire both into
  `discoverArtifacts` and `buildReferenceIndex`, and extend `RelevantFile` to
  cover the new file extensions. Add a constant to the `Families` map key
  documentation.
- **Adjust family scope** → pass a non-nil `Options.Families` map to
  `AnalyzeContext` to restrict processing to a subset of families. The `familyEnabled`
  predicate gates all discovery and reference recording on this map.

## Gotchas / invariants

- Template expressions (`{{` or `${`) in a reference value are resolved when
  a static expander can render them (ApplicationSet `git`, `list`, `matrix`,
  and `merge` generators expand before matching); anything that still carries
  a template expression after expansion — dynamic generators, legacy `path:`
  values, and other families — is recorded as ambiguous, not used. There is
  no partial resolution beyond that expansion.
- Ansible role reachability is two-step: a role is only classified as `in_use`
  if a playbook that references it is itself reached by a `ansible-playbook`
  invocation found in the content. Roles in unreached playbooks are treated
  as unused.
- Kustomize reachability is path-keyed per `(repoID, cleanDir)` so distinct
  overlays sharing a basename (such as `apps/a/overlays/prod` and
  `apps/b/overlays/prod`) never cross-mark each other. Structured ArgoCD
  `Application`, ArgoCD `ApplicationSet` (`git.directories`, `git.files`,
  `list.elements`, `matrix`, `merge`), and Flux `Kustomization` references seed
  cycle-safe BFS propagation across kustomization `bases`, `resources`, and
  `components` edges; unused overlays do not keep their exclusive bases alive.
- `Row.ID` is `family:repoID:path`. Two artifacts with the same family, repo,
  and path would collide; the `appendUniqueArtifact` deduplication prevents
  this within a single `AnalyzeContext` call but does not prevent cross-call
  duplicates if the caller merges results.

## Related docs

- `docs/public/architecture.md` — pipeline and ownership table
- `docs/public/reference/http-api.md` — cleanup-truth HTTP surface
- `go/internal/relationships/README.md` — complement: evidence-based
  relationship extraction
