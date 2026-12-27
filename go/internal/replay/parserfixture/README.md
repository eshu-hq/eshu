# replay/parserfixture

Deterministic record/replay of parser-emitted `facts.Envelope` values, with
provenance, for the offline replay tier (R-7, epic #4102 Phase 2).

## Purpose

Parsers in the out-of-tree `eshu-collector-git-satellite` binary turn source
files into `map[string]any` payloads wrapped in durable `"file"` fact envelopes
with provenance (`SourceRef.SourceURI` = the file path, a stable fact key, and
a source-record id). This flavor records those canonical envelopes over a source
tree and replays them credential-free, so a parser-fact provenance regression
(a dropped or changed `SourceURI`/`SourceRecordID`/line ref) is detectable by an
offline gate without running the satellite or shipping a source tree.

It is a sibling of `replay/cassette` (which records live-collector facts). The
two share the canonical serialization core in `replay` (`Canonicalize`).

## The seam recorded at

The flavor stays pure Go in core (no `internal/parser`, `collector/repo/git`,
tree-sitter, or CGO imports) and records at the pinned satellite subprocess
seam:

```
eshu-collector-git-satellite record -tree <absTree> -repo-id <repoID> -scope-id <scopeID>
   -> canonical parserfixture JSON on stdout (real parser + real file-fact envelope seam)
   -> parserfixture.Emitter decodes/validates and materializes []facts.Envelope
```

`Emitter` resolves the satellite binary via `EmitterOptions.SatelliteBinary`,
falling back to `gitsatellite.ResolveBinaryPath(os.Getenv)`. When the binary is
missing or exits non-zero, `Emitter.Next` fails closed with a wrapped error
naming `ESHU_COLLECTOR_GIT_SATELLITE_BINARY`.

## Pieces

- `Emitter` (`emitter.go`) — record side. Normalizes `TreePath` to an absolute
  path, runs `eshu-collector-git-satellite record -tree ...` as a subprocess,
  validates the emitted canonical fixture JSON, and yields the file fact
  envelopes as one `collector.CollectedGeneration` (honoring custom
  `GenerationID` or deriving `replay.DerivedGenerationID(ScopeID)`). Reads local
  files via the satellite only; no network, no credentials.
- `Record` (`recorder.go`) — drains an `Emitter` and writes a canonical fixture.
  Re-recording the same tree is byte-identical (canonical determinism).
- `Source` (`source.go`) — replay side. Loads a fixture and reproduces the same
  envelopes (including provenance) credential-free. Implements `replay.Source`.
- `File`/`Scope`/`Fact` (`format.go`) — the fixture JSON schema and validation.
  `SourceURI` is a required fact field: a fixture that drops provenance is
  rejected at load.
- `portable.go` — the portability seam. `portableize` replaces the absolute
  repository root with a `{{REPO_ROOT}}` sentinel on record; `rehydrate` binds it
  back to the local checkout on replay. This is what makes a committed fixture
  machine-independent.

## Fixture format

```json
{
  "language": "git",
  "schema_version": "1",
  "scope": {
    "scope_id": "parser_fixture:go_comprehensive",
    "source_system": "git",
    "scope_kind": "repository",
    "collector_kind": "git",
    "generation_id": "canonical-generation-<hash(scope_id)>",
    "observed_at": "2000-01-01T00:00:00Z",
    "repo_id": "go_comprehensive",
    "facts": [
      {
        "fact_kind": "file",
        "stable_fact_key": "file:go_comprehensive:basic_functions.go",
        "payload": { "...": "parser output, verbatim" },
        "source_uri": "<absolute file path>"
      }
    ]
  }
}
```

`generation_id` is the canonical value derived from `scope_id`
(`replay.DerivedGenerationID`); the emitter stamps it so the live run's
generation_id already equals its recorded/replayed form (record is a no-op on
it, and live == replayed exactly).

Note: a `file` fact's payload embeds the parser output under `parsed_file_data`,
which carries the absolute `path`, and `source_uri` is the absolute file path.
Recordings driven over an absolute tree are therefore machine-specific. A
committed fixture must instead be portable: record with `RecordOptions.RepoRoot`
so the repository root is tokenized to `{{REPO_ROOT}}`, and replay it with
`NewSourceRehydrated(path, repoRoot)` so the sentinel binds back to the local
checkout and the envelopes match the live satellite byte-for-byte. A temp-dir
recording (no `RepoRoot`) keeps absolute paths and replays through `NewSource`.

## Committed fixtures (C-3, #4175; C-12, #4365)

Every parser in `specs/parser-backing-ledger.v1.yaml` (cloudformation,
dockerfile, hcl, yaml) has a portable committed fixture under
`testdata/fixtures/<parser>.fixture.json`, recorded over a package-local,
parser-focused tree in `testdata/trees/<parser>/`. These back the C-1
replay-coverage manifest's `parser:<name>` surfaces, taking parser coverage to
100% of the ledger.

The package can also carry C-12 language-scoreboard fixtures whose
`parser:<language>` surface names an exact language from
`specs/language-feature-parity-ledger.v1.yaml` without expanding the blocking
parser-backing-ledger denominator. `json.fixture.json` and `sql.fixture.json`
are recorded from their matching package-local trees and satisfy the
visibility-only `json` and `sql` rows in the language parser scoreboard.

`committed_fixtures_test.go` is the proof gate (`proof_gate: parserfixture-tests`
in the manifest):

- `TestCommittedParserFixturesAreCurrent` verifies every committed fixture is
  portable, rehydrates cleanly, and matches canonical `Record` output; when
  `ESHU_COLLECTOR_GIT_SATELLITE_BINARY` is set (or `-update-fixtures` is
  passed), it re-records every tree with the live satellite and asserts
  byte-for-byte parity.
- `TestCommittedParserFixturesReplayGreenWithProvenance` replays each committed
  fixture (rehydrated) and asserts the envelopes + `SourceRef` provenance match
  the emitter, resolve to real source files under `testdata/trees/`, and carry
  the intended parser's language and non-empty domain signature.
- `TestLedgerCasesMatchSpec` fails if the parser-backing ledger gains or loses a
  parser without a matching C-3 fixture, keeping that denominator at 100%.

Regenerate after a deliberate satellite parser change, then review the diff:

```bash
cd go && ESHU_COLLECTOR_GIT_SATELLITE_BINARY=/path/to/eshu-collector-git-satellite \
  go test ./internal/replay/parserfixture/ -update-fixtures -count=1
```

## R-5 integration status

R-7 ships with its own offline round-trip + provenance-regression Go test
(`acceptance_test.go`, `provenance_test.go`) — that is the load-bearing offline
gate for this flavor. The clean seam for offline replay tiers to exercise these
fixtures is `parserfixture.Source` (a `replay.Source`) plus
`parserfixture.NewSource(path)` and `parserfixture.NewSourceRehydrated(path,
repoRoot)`.

## Validate

Hermetic pure-Go run (stub helper-process satellite, zero CGO):

```bash
cd go && CGO_ENABLED=0 go test ./internal/replay/parserfixture/... -count=1
```

Live pinned satellite parity run:

```bash
cd go && ESHU_COLLECTOR_GIT_SATELLITE_BINARY=/path/to/eshu-collector-git-satellite \
  CGO_ENABLED=0 go test ./internal/replay/parserfixture/... -count=1
```
