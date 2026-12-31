# Pre-Push Merge Step

`make pre-push` tests the branch head, but GitHub's merge ref tests the head
merged with `origin/main`, and main moves between the two.
A head can compile on its own and still fail on the main it lands on: #7053
vetted clean at its head and failed CI because main had moved a package one of
its tests imported. The merge step (`scripts/lib/common/pre-push-merge.sh`) runs that
check locally before a push or CI cycle is spent.

## What it runs

1. `git merge-tree --write-tree <base> HEAD`, where the base is `origin/main`
   unless a stacked branch overrides it (see the header of
   `scripts/dev/pre-push.sh`). The committed HEAD is what is
   merged; uncommitted edits are reported and are not part of the merged tree.
2. A conflict fails the run and lists the conflicting paths. A merge git cannot
   compute also fails the run; on a shallow clone that is usually a missing
   merge base, and the message suggests `git fetch --deepen=200 origin main`.
3. The merged tree is checked out into
   `$(git rev-parse --absolute-git-dir)/eshu-pre-push-merge/tree`, a stable
   directory under the worktree's own git dir. It never appears in
   `git status`, `git worktree remove` deletes it, and later runs update it in
   place.
4. `go vet ./...` runs in the merged tree's `go/` module.

The run summary prints the merge tree id as
`merge tree: <tree> (HEAD <sha> + <base> <sha>)`.

## When it skips or runs directly on HEAD

The step prints why it skipped or took the fast path instead of passing silently:

- The merged tree's Go inputs, meaning `go/` plus every local `replace`
  directory in `go/go.mod`, are identical to the base's. The merge adds nothing
  main's own CI has not already vetted, so the step skips.
- HEAD already contains the base (the usual state right after a rebase), Go
  inputs changed, and the worktree is clean. The merged tree is HEAD's own
  tree, so the step skips materializing a duplicate checkout and runs
  whole-module `go vet ./...` directly in the worktree's warm `go/` directory
  (ensuring cross-package compile breakage is still caught locally while the
  `go-vet` registry gate is `pre_push: deferred`). When the worktree has
  uncommitted edits, it reports them and materializes committed HEAD instead
  so uncommitted edits are never mixed into the merge check.

## Why `go vet` and a stable directory

`go vet` type-checks every package and its tests, so it reports every compile
error `go build` would, except link-only errors, and test-file breakage too.
Measured on this repository (#7111) on a shared developer host that was under
load (load average 14-27), so read these as load-affected figures, not floors:

| Operation | Seconds |
| --- | --- |
| `git merge-tree --write-tree` | 0.04–0.05 |
| First checkout of the merged tree | 8.0 |
| Incremental update after 5 main commits | 0.3–2.6 |
| `go vet ./...`, first run in a worktree | 67.1 |
| `go vet ./...`, warm, after main moved 5 commits | 20.1–24.2 |
| `go build ./...`, warm (links every command; not used) | 63.1–138.0 |

Go's vet cache is keyed on the source directory. Vetting the same packages in
a fresh temporary directory took 19.4s against 2.1s in a reused one, so the
tree lives in one directory per worktree rather than a new temp directory
per run.

## What it costs beyond time

- **Disk.** The merged tree is a full checkout of the repository, about 148 MiB
  (`git ls-tree -r -l HEAD`), plus its own Go build and vet cache, kept once
  per worktree under that worktree's git dir until `git worktree remove`.
  Separately, the `docs-cli-env-refs` gate now runs on docs pushes and leaves a
  Go cache of about 1 GB per worktree in `.gocache-docs-cli-env-refs-*`. A
  machine with many worktrees can fill its disk on these; delete the caches of
  worktrees you have finished with.
- **One run per worktree.** Two `make pre-push` runs in the same worktree share
  one merged-tree directory. The second fails closed with
  `another pre-push (pid N) is using ...` instead of rewriting the tree under
  the first; rerun it after the first finishes. A lock left by a dead or killed
  run is taken over on the next run, and a stale `index.lock` in the merged
  tree is cleared, so a killed run never wedges later runs. Separate worktrees
  do not share a tree.
- **Race step.** `go test -race` runs on the changed packages only, with no
  cap: 8-54s measured for a single package (the first race build of a package
  is the slow one); wall time for many packages was not measured. The race and merge-vet steps plus the new floor
  gates added 32-52s to a full run in the load-matched pair (n=2 per arm; +45s,
  12% of the total), and an earlier, busier six-round set put the new steps at
  about 55s. Rerunning an unchanged merge tree is about 10s; after main moves
  it is 20-30s. A change that touches more than
  20 packages prints a warning with the count. The
  threshold is a warning, never a skip, because a skipped race run would read
  as a pass. The header of `scripts/dev/pre-push.sh` names the environment
  variable that moves the threshold.

## Review receipts

The merge step does not change `ci-gates review-attest`. A review receipt
binds the reviewed diff, not the merge. Run it with no flags:

```bash
go -C go/tools run ./internal/devcmd/ci-gates review-attest capture
go -C go/tools run ./internal/devcmd/ci-gates review-attest verify
```

- Without `--base`, capture stores the sha of `git merge-base origin/main HEAD`.
  The receipt then binds the merge base and the diff the review covered, and
  `verify` reuses that stored base, so it still passes when main moves while
  `make pre-push` runs. The review files default to
  `<git-dir>/eshu-review/<branch>/`.
- Known trap: an explicit `--base origin/main` binds main's moving tip.
  `make pre-push` fetches main first, so `review-attest verify` fails with
  `base_commit changed` whenever main moved between capture and push. A failure
  is a base move: the Rebase Waiver table in `eshu-code-review` decides whether
  a review reruns, and the default merge-base capture avoids the failure.
- The `review-attest-pre-push` hook runs the same check at `git push` for agent
  pushes only. It reads the receipt, never fetches, and so adds no base move.
  After a rebase onto a moved main, the receipt-less lanes can carry the push
  without a new review when the hook can replay each reviewed commit onto
  `origin/main` and prove the result (identical, or a small conflict fix inside
  `specs/review-lanes.v1.yaml`'s caps). Under `specs/review-lanes.v1.yaml`,
  everything under `scripts/tests/` (self-tests, `suites/`, and relocated
  JSON/YAML/text fixtures) is append-only `test_class` on Tier S, while any
  file named literally in `gate_roots` remains in `excluded_paths`. An owner order covers one push when it
  cannot. An agent may push a release tag when its commit is already on `origin/main`; it never moves or deletes a tag. See [pre-commit hooks](pre-commit-hooks.md#review-receipt-on-agent-pushes).

The merge the floor vetted is recorded in the pre-push summary line,
`merge tree: <tree> (HEAD <sha> + origin/main <sha>)`: the floor tested the
merge of that HEAD with that origin/main commit, and nothing later. `main` has
no merge queue (turned off 2026-10-16), so no `merge_group` run re-tests the
landing merge; the required checks on the PR head are the authority.

## What it does not catch

It catches a merge that no longer compiles or vets. It does not catch a
combination that still compiles but behaves differently, for example main
wrapping a value in a new type that a branch type-asserts on. The required checks on the PR head remain the authority for
behavior; no run tests the exact landing merge.
