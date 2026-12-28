# lanes

## Purpose

Decide whether an agent push can go without a fresh review receipt, using only
git objects. `attestation.PrePush` calls `Checker.CheckLanes` after the receipt
check failed; a passing lane lets the push through and a refusal lists the first
failing criterion of every lane.

## Ownership boundary

| Owns | Does not own |
|---|---|
| The four lanes and their proof from git | The receipt format and `Verify` (`attestation`) |
| Reading `specs/review-lanes.v1.yaml` at the anchor commit | The numbers and path lists: the spec is the data source |
| Measuring a conflict region's choice count | Open findings, PR claims, checks and the PR comment (not read; logged as unenforced) |

## Layout

| File | Contents |
|---|---|
| `spec.go` | `Spec`, `ParseSpec`, `LoadSpecAt`, `SpecPath`, path matchers |
| `check.go` | `Checker`, the anchor, the lane names |
| `delta.go` | tier S measurement: size caps, file classes, excluded paths, test-line deletion, skip patterns, symlinks and submodules |
| `replay.go` | rebase replay with `git merge-tree`, the three rebase lanes |
| `regions.go` | conflict marker parsing and the choice count |

## Lanes

| Lane | Applies when | Proof |
|---|---|---|
| `tier-s` | the anchor is an ancestor of HEAD | `git diff --numstat` since the anchor stays within the size caps, every file is in a listed class, none is an excluded or gate-named path (gate-named: a gate definition, a workflow or a `.pre-commit-config.yaml` hook entry names it; excluded: `.github/`, the review hook source and its scripts, the agent-rule files), an existing test-class file only gains lines after its last line (a deleted, changed or inserted line fails: patterns cannot list every wrapper that switches a test off), no added line matches a skip pattern (anything that disables a test: `t.Skip`, `// +build`, `os.Exit(`, `TestMain(`, `testing.Short`, `test.run` or `test.skip`, `os.Args` in a Go test, a bare `return` in a test, `exit` or `return 0` in a test script) |
| `rebase-identical` | history was rewritten and no commit conflicted | each anchor commit replays onto main to exactly the tree the branch holds |
| `row-4a` | rewritten, at least one conflict, within `conflict_lanes.row_4a` | conflicted files are in tier S classes and not excluded; resolutions stay inside the conflict regions |
| `conflict-fix` | rewritten, one conflicted file, within `conflict_lanes.conflict_fix` | any file type except an excluded path |

Commits added after a replayed rebase must also pass tier S on their own diff.
Reworded or squashed commits, a merge commit in either range, an edit outside a
conflict region, leftover markers and any non-conflicted file that differs from
its replay fail the lane.

## Dependencies

`attestation` for `GitRepo`, `Receipt` and the request and verdict types, and
`gopkg.in/yaml.v3` for the spec. The tests use `attestation/testrepo`.

## Operator signals

The package logs nothing itself. `attestation.PrePush` records the lane, the
anchor head, the counts and the unenforced list for passes and refusals in
`push-log.jsonl`, and prints them on a pass.

## Change guidance

- A new number or path list belongs in the spec, never in Go, except the spec's
  own path.
- Excluding more is always safe; widening a lane needs a ruling and a RED fixture
  that shows what it now admits.
- Every skip pattern and excluded path needs a fixture in `delta_test.go` or
  `replay_test.go`.
