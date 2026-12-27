# Supplying Prebuilt CI `.scip` Artifacts and Pure-Go `go/types`

Hosted Eshu obtains compiler-exact code-graph edges (`CALLS`, `REFERENCES`, and
`IMPLEMENTS`) in `eshu-collector-git` without requiring external language
compilers or `scip-*` binaries inside the runtime container. Prebuilt `.scip`
ingestion, pure-Go `go/types`, and per-scope `truth.level = "exact"`
certification activate once deployments run the paired `eshu-collector-git`
(post-`v0.2.0`) and `eshu-api` (post-`v0.7.0`) satellite images.

## Prebuilt CI `.scip` Artifact Ingestion

On every repository snapshot, `eshu-collector-git` automatically discovers
prebuilt `.scip` protobuf artifacts regardless of `SCIP_INDEXER`:

- **Repository-local paths** (discovered outside `.gitignore` so untracked CI
  outputs are ingested):
  - `index.scip`
  - `*.scip` at repository root
  - `.eshu/*.scip`
  - `.scip/*.scip`
- **Explicit intake paths**: set `ESHU_SCIP_ARTIFACT_PATHS` (comma-separated
  file paths) or pass `scip_artifact_paths` (`[]string`) in `Request.Config`.

### CI Example (Go with full module cache)

```bash
scip-go --output .eshu/index.scip
```

Or publish the artifact to a mounted path read by the collector:

```bash
export ESHU_SCIP_ARTIFACT_PATHS=/var/lib/eshu/scip/service-a.scip
```

### Validation and Safety Guardrails

- **Bounded size and count**: `128 MiB` per `.scip` file and `16` artifacts per
  repository. Oversize or excess files skip gracefully without failing the
  snapshot.
- **Symlink containment**: Repository-local `.scip` paths must resolve inside
  the canonical repository root (`reason="symlink_escaped"` otherwise).
- **Document and line-span checks**: Every `.scip` document path must exist in
  the current snapshot and bound definitions must fall within file line counts;
  unmatched or corrupt artifacts skip gracefully (`no_matching_files`,
  `corrupt_protobuf`) and never stamp `exact_resolution_covered`.
- **Telemetry**: `eshu_dp_collector_scip_artifacts_ingested_total`,
  `eshu_dp_collector_scip_artifacts_skipped_total`, and
  `eshu_dp_collector_scip_edges_emitted_total`.

## Pure-Go `go/types` Pass

Enabled by default for Go repositories (`ESHU_GO_TYPES_ENABLED=false` or
`Request.Config["go_types_enabled"] = false` opts out), `eshu-collector-git`
runs stdlib `go/parser` + `go/types` over in-repo Go packages with zero external
`go` toolchain binary:

- Emits compiler-proven `CALLS` and `REFERENCES` edges
  (`resolution_method = "declared"`) and structural `IMPLEMENTS` edges.
- Marks Go web framework roots (`gin`, `echo`, `fiber`) and Go test roots
  (`Test*`, `Benchmark*`, `Fuzz*`, `Example*`, `TestMain`, enabling Go
  cross-repo `test_only_consumers`).
- Emits closed per-scope exactness blockers: `go_reflection_unresolved`,
  `go_unsafe_pointer`, `go_build_tag_excluded` (covering both `//go:build` /
  `// +build` directives and implicit `GOOS`/`GOARCH` filename suffixes),
  `go_cgo_unresolved`, `go_assembly_unresolved`, `go_unmodeled_framework`, and
  `go_types_incomplete`.
- When external third-party module types are unavailable inside the container,
  `go/types` emits `go_types_incomplete`. Supplying a validated CI-built `.scip`
  artifact clears `go_types_incomplete` for covered files while retaining
  dynamic blockers such as `go_reflection_unresolved` and `go_unsafe_pointer`.

## Related Documentation

- [Dead-Code Reachability Spec](../reference/dead-code-reachability-spec.md)
- [Dead-Code Language Maturity](../reference/dead-code-language-maturity.md)
- [Environment Variables](../reference/environment-variables.md)
