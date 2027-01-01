# testutil/recorded

## Purpose

Pure-Go loader and SHA-256 source-drift verifier for canonical JSON parser
fixtures recorded by `eshu-collector-git-satellite record -file` and
`record -tree`. Keeps core unit and accuracy-gate tests decoupled from
CGO/tree-sitter parser packages while guaranteeing that any drift in inline
test sources or checked-in corpus fixtures fails loudly. See `doc.go` for the
godoc contract.

## Ownership boundary

Test helpers only, no production behavior. Depends only on the Go standard
library and `internal/content/policy` (pure-Go digest constant). No production
file may import this package.

## Exported surface

- `FileFixture` — wire shape written by `eshu-collector-git-satellite record -file`,
  decoded strictly (`DisallowUnknownFields` + no trailing JSON data) while
  allowing arbitrary keys inside `Payload`.
- `TreeFixture`, `TreeScope`, `TreeFact` — wire shape written by
  `eshu-collector-git-satellite record -tree`, with optional `ImportsMap`
  recorded from `collect -sdk-stdio` for cross-file import-binding suites.
  Decoded strictly (`DisallowUnknownFields` + no trailing JSON data) on both
  checked-in loads and live satellite equivalence checks, while allowing
  arbitrary keys inside each fact `Payload`. Tree equivalence against live
  satellite output covers both each fact `Payload` and the full fact envelope
  emitted by `eshu-collector-git` v0.3.3 (`collector_kind`, `fact_kind`,
  `stable_fact_key`, `source_uri`, `source_confidence`); it does not claim raw
  byte equality. Every recorded `TreeFact` must carry a non-empty
  `SourceConfidence` (`source_confidence`, without `omitempty`), enforced
  fail-closed at load time and tamper-bound via `payload_sha256`.
- `LoadFile(t, fixturePath, source)` — loads a recorded single-file fixture,
  verifies `sha256(source) == SourceSHA256`, and returns the decoded `FileFixture`.
- `LoadFileFromSource(t, fixturePath, sourcePath)` — reads `sourcePath` from
  disk and delegates to `LoadFile`.
- `LoadTree(t, fixturePath, sourceFiles, repoRoot)` — loads a recorded tree
  fixture, verifies canonical `path\x00body\x00` SHA-256 over `sourceFiles`,
  rehydrates `{{REPO_ROOT}}` to `repoRoot`, and returns `TreeFixture`.
- `LoadTreeFromDir(t, fixturePath, dirPath, requiredExts, repoRoot)` — verifies
  every file under `dirPath` matching `requiredExts` is recorded, verifies the
  canonical tree SHA-256 over the recorded files on disk, rehydrates
  `{{REPO_ROOT}}`, and returns `TreeFixture`.
- `NormalizeGoTypes(v)` — recursively converts JSON-decoded slices and integral
  numbers (`[]any` of maps to `[]map[string]any`, `[]any` of strings to
  `[]string`, integral `float64` to `int`) for test helpers that assert
  in-memory Go slice types.

## Telemetry

None. Test helpers emit no signals.
