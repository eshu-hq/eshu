#!/usr/bin/env bash
#
# test-verify-moved-file-refs.sh - Go-path mirror cases for
# verify-moved-file-refs.sh.
#
# Builds throwaway git repos that reproduce the #6061 shape the gate exists to
# catch (a branch moves a Go file and leaves a pointer to the path it vacated)
# and, just as importantly, the shapes it must NOT catch: a reference that was
# already dead at the base, which is how every deliberate negative fixture in
# this repo (`does_not_exist.go`, `no_such_handler_file.go`, the
# telemetry-coverage ghost rows, the cigates selector's synthetic `r.go`) stays
# green. A gate that failed on those would be unfixable. Markdown-path cases
# live in test-verify-moved-file-refs-md.sh; shared builders live in
# lib/test-verify-moved-file-refs-harness.sh.
#
# Runs without Postgres, NornicDB, or a Go build.
set -euo pipefail

# shellcheck source=scripts/tests/test-verify-moved-file-refs-harness.sh
. "$(cd "$(dirname "$0")" && pwd)/test-verify-moved-file-refs-harness.sh"

# 1. THE CORE CASE: branch moves the file, doc still points at the old path.
repo="$(new_repo)"
mkdir -p "$repo/go/internal/reducer/widgetfam"
git -C "$repo" mv go/internal/reducer/widget.go go/internal/reducer/widgetfam/widget.go
git -C "$repo" commit -qm "move widget family"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "fails when a branch moves a file and leaves a reference" 1 "$rc"
check_output "names the referencing site" "docs/design.md" "$out"
check_output "names the repoint target" "go/internal/reducer/widgetfam/widget.go" "$out"
rm -rf "$repo"

# 2. Same move, but the reference was updated: clean.
repo="$(new_repo)"
mkdir -p "$repo/go/internal/reducer/widgetfam"
git -C "$repo" mv go/internal/reducer/widget.go go/internal/reducer/widgetfam/widget.go
printf 'See go/internal/reducer/widgetfam/widget.go for the widget family.\n' >"$repo/docs/design.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "move widget family and repoint"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "passes when the branch repoints its own reference" 0 "$rc"
rm -rf "$repo"

# 2b. CITATION STYLE: the reference drops the leading "go/" and is written in
#     Go-import style. This is the dominant citation style in this repo's docs,
#     AGENTS.md files and Go comments, and greping only the repo-root-relative
#     form git diff reports made it invisible -- #6781 Part B shipped ~20
#     dangling bare-style citations past a clean gate run.
repo="$(new_repo)"
printf 'See internal/reducer/widget.go for the widget family.\n' >"$repo/docs/design.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "cite the widget family without the go/ prefix"
mkdir -p "$repo/go/internal/reducer/widgetfam"
git -C "$repo" mv go/internal/reducer/widget.go go/internal/reducer/widgetfam/widget.go
git -C "$repo" commit -qm "move widget family"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "fails on a bare Go-import-style citation with no go/ prefix" 1 "$rc"
check_output "names the bare-style referencing site" "docs/design.md" "$out"
rm -rf "$repo"

# 3. ATTRIBUTION: a path deleted BEFORE the base is inherited debt. The branch
#    did not break that reference, so the gate must stay silent about it --
#    the header's "inherited debt did not change, so it cannot either", and
#    what keeps the disclosed residual debt from failing unrelated PRs.
#    The branch must ALSO vacate something real, or the case exits through the
#    same "vacates no tracked" early return as case 4 and proves nothing about
#    attribution. That is precisely how the first version of this case was
#    vacuous: its fixture only appended doc lines, so vacated_n was 0 and the
#    gate never reached the scan. The "1 vacated path" assertion below is
#    what makes the silence meaningful, and 3b is what proves it is
#    attribution rather than an inability to see the reference at all.
repo="$(new_repo)"
root="$(git -C "$repo" rev-parse HEAD)"
printf 'package reducer\n' >"$repo/go/internal/reducer/gadget.go"
{
  printf 'See go/internal/reducer/widget.go for the widget family.\n'
  printf 'See go/internal/reducer/gadget.go for the gadget family.\n'
} >"$repo/docs/design.md"
git -C "$repo" rm -q go/internal/reducer/widget.go
git -C "$repo" add -A
git -C "$repo" commit -qm base-debt
mkdir -p "$repo/go/internal/reducer/gadgetfam"
git -C "$repo" mv go/internal/reducer/gadget.go go/internal/reducer/gadgetfam/gadget.go
{
  printf 'See go/internal/reducer/widget.go for the widget family.\n'
  printf 'See go/internal/reducer/gadgetfam/gadget.go for the gadget family.\n'
} >"$repo/docs/design.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "move gadget family and repoint"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "ignores a reference that was already dead at the base" 0 "$rc"
check_output "reached the scan instead of the early exit" "1 vacated path" "$out"

# 3b. CONTROL for case 3. Same tree, base widened past the deletion: the
#     inherited reference IS reported. Without this, case 3 passing could mean
#     the gate simply cannot see that reference.
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "widening the base past the deletion reports the inherited reference" 1 "$rc"
check_output "names the inherited dead path" "go/internal/reducer/widget.go" "$out"
rm -rf "$repo"

# 4. A branch that vacates nothing exits early and cheaply.
repo="$(new_repo)"
printf 'unrelated change\n' >>"$repo/docs/design.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "unrelated"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "passes when the branch vacates no tracked path" 0 "$rc"
check_output "says it had nothing to check" "vacates no tracked" "$out"
rm -rf "$repo"

# 5. Outright DELETION (no rename target) still fails, with deletion wording.
repo="$(new_repo)"
git -C "$repo" rm -q go/internal/reducer/widget.go
git -C "$repo" commit -qm "delete widget"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "fails when a branch deletes a referenced file" 1 "$rc"
check_output "says the path was deleted" "was deleted by this branch" "$out"
check_output "points a delete at the branch's added files" "among the files this branch ADDED" "$out"
rm -rf "$repo"

# 5b. A move PLUS a rewrite too heavy for git to pair. This is the shape the
# deletion wording exists for: -M is left at its default similarity on purpose,
# so this arrives as D+A rather than R, `new` is empty, and the gate cannot name
# a target. Lowering the threshold would not fix it -- it would make git pair the
# delete with whatever add happened to be closest, so a CONFIDENTLY WRONG target
# would replace honest "drop or rewrite" guidance. The message points at the
# branch's added files instead, which is true without guessing which one.
repo="$(new_repo)"
git -C "$repo" rm -q go/internal/reducer/widget.go
mkdir -p "$repo/go/internal/reducer/widgetfam"
printf 'package widgetfam\n\n// Rewritten in the move: nothing here resembles the old file.\nfunc New() int { return 0 }\n' \
  >"$repo/go/internal/reducer/widgetfam/widget.go"
git -C "$repo" add -A
git -C "$repo" commit -qm "move widget and rewrite it"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "fails when a move+rewrite is unpaired by git" 1 "$rc"
check_output "unpaired move still names the vacated path" "was deleted by this branch" "$out"
check_output "unpaired move points at the added files" "among the files this branch ADDED" "$out"
rm -rf "$repo"

# 6. The allowlist exempts a deliberately historical reference.
repo="$(new_repo)"
mkdir -p "$repo/go/internal/reducer/widgetfam"
git -C "$repo" mv go/internal/reducer/widget.go go/internal/reducer/widgetfam/widget.go
printf '# historical transcript, repointing would falsify the record\n' \
  >"$repo/scripts/baselines/moved-file-refs-allowlist.txt"
printf 'docs/design.md:go/internal/reducer/widget.go\n' \
  >>"$repo/scripts/baselines/moved-file-refs-allowlist.txt"
git -C "$repo" add -A
git -C "$repo" commit -qm "move widget family with allowlist"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "allowlist exempts a deliberately historical reference" 0 "$rc"
rm -rf "$repo"

# 7. An allowlist entry is scoped to one file: it must not exempt a DIFFERENT
#    referencing file naming the same vacated path.
repo="$(new_repo)"
mkdir -p "$repo/go/internal/reducer/widgetfam"
git -C "$repo" mv go/internal/reducer/widget.go go/internal/reducer/widgetfam/widget.go
printf 'Also see go/internal/reducer/widget.go here.\n' >"$repo/docs/other.md"
printf 'docs/design.md:go/internal/reducer/widget.go\n' \
  >"$repo/scripts/baselines/moved-file-refs-allowlist.txt"
git -C "$repo" add -A
git -C "$repo" commit -qm "move widget family, allowlist only one file"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "allowlist does not leak to another referencing file" 1 "$rc"
check_output "still reports the unallowlisted file" "docs/other.md" "$out"
rm -rf "$repo"

# 7b. RETIRED FRAGMENTS (#13612): an entry under allowlist.d/ no longer
#     exempts. The directory was deleted and the gate reads only the single
#     allowlist file, so the fragment that used to pass now fails. The
#     control below (the same entry in the main file passes) proves the
#     failure is the retired fragment path, not an invisible fixture.
repo="$(new_repo)"
root="$(git -C "$repo" rev-parse HEAD)"
mkdir -p "$repo/go/internal/reducer/widgetfam" "$repo/scripts/moved-file-refs-allowlist.d"
git -C "$repo" mv go/internal/reducer/widget.go go/internal/reducer/widgetfam/widget.go
printf 'docs/design.md:go/internal/reducer/widget.go\n' \
  >"$repo/scripts/moved-file-refs-allowlist.d/go-internal-reducer.txt"
git -C "$repo" add -A
git -C "$repo" commit -qm "move widget family with fragment entry"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "allowlist.d fragment no longer exempts a historical reference" 1 "$rc"
check_output "names the vacated path despite the fragment" "go/internal/reducer/widget.go" "$out"
check_output "reports docs/design.md as an unexempted referrer" "  docs/design.md:" "$out"
printf 'docs/design.md:go/internal/reducer/widget.go\n' \
  >"$repo/scripts/baselines/moved-file-refs-allowlist.txt"
git -C "$repo" rm -q scripts/moved-file-refs-allowlist.d/go-internal-reducer.txt
git -C "$repo" add -A
git -C "$repo" commit -qm "move the entry into the main allowlist"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "the same entry in the main allowlist file still exempts" 0 "$rc"
rm -rf "$repo"

# 8. Usage contract.
set +e
"$gate" --help >/dev/null 2>&1
rc=$?
set -e
check "--help exits 0" 0 "$rc"

set +e
"$gate" --bogus-flag >/dev/null 2>&1
rc=$?
set -e
check "an unknown flag exits 2" 2 "$rc"

# 9. FAILS CLOSED. An unresolvable --base must abort with exit 2, never exit 0.
#    The evidence note cites this as the reason the gate can never pass
#    silently, so the claim needs a case rather than a one-off manual run. The
#    all-zero ref is used deliberately: it resolves in no clone, and the gate
#    aborts at the `git diff` before any sweep, so this case costs one git call.
repo="$(new_repo)"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh \
  --base 0000000000000000000000000000000000000000 2>&1)"
rc=$?
set -e
check "an unresolvable base exits 2, not 0" 2 "$rc"
check_output "says the scan did not run" "the scan did not run" "$out"
rm -rf "$repo"

# 10. PULL REQUEST MERGE REF (#10222). On a pull_request run the job checks out
#     GitHub's merge ref, whose first parent is the base branch as it stood
#     when the ref was built. Diffing against origin/$GITHUB_BASE_REF fetched at
#     job time also contains commits that landed on the base afterwards, and
#     reads each one as this branch's own change. The gate must diff against
#     the first parent, and only for a pull_request event on a two-parent HEAD.

repo="$(new_merge_ref_repo other)"
set +e
out="$(run_gate_env "$repo" GITHUB_EVENT_NAME=pull_request GITHUB_BASE_REF=main)"
rc=$?
set -e
check "merge ref: a base that moved after the ref was built adds no change" 0 "$rc"
check_output "merge ref: the moved base tip is not read as the PR's deletion" "vacates no tracked" "$out"

# 10b. CONTROL. An explicit override still wins over the merge ref parent, and
#      pointing it at the moved tip brings the false failure back. Without this,
#      10 passing could mean the fixture never exercised the moved base.
set +e
out="$(run_gate_env "$repo" GITHUB_EVENT_NAME=pull_request GITHUB_BASE_REF=main \
  ESHU_MOVED_FILE_REFS_BASE=origin/main)"
rc=$?
set -e
check "merge ref: an explicit base override still wins" 1 "$rc"
check_output "merge ref: the control reads the later main commit as a deletion" \
  "go/internal/reducer/future.go" "$out"
rm -rf "$repo"

# 10c. The PR's own move is still caught on the merge ref, and only the PR's
#      own move: the later main commit must not be counted with it.
repo="$(new_merge_ref_repo move)"
set +e
out="$(run_gate_env "$repo" GITHUB_EVENT_NAME=pull_request GITHUB_BASE_REF=main)"
rc=$?
set -e
check "merge ref: a PR that moves a file and leaves a reference still fails" 1 "$rc"
check_output "merge ref: names the moved path" "go/internal/reducer/widget.go" "$out"
case "$out" in
  *future.go*)
    printf 'FAIL merge ref: the later main commit was counted with the PR: %s\n' "$out" >&2
    failures=$((failures + 1))
    ;;
  *) printf 'ok   merge ref: the later main commit is not counted with the PR\n' ;;
esac
rm -rf "$repo"

# 10d. GUARDS. Parent 1 is the base only for a pull_request event on a
#      two-parent HEAD. A developer who merged main into a feature branch has a
#      two-parent HEAD whose first parent is their own tip, already carrying the
#      move; trusting it would hide the move. Each case below must still fail.
repo="$(new_local_merge_repo)"
set +e
out="$(run_gate_env "$repo")"
rc=$?
set -e
check "guard: a local merge with no event still sees the move" 1 "$rc"
check_output "guard: no event names the moved path" "go/internal/reducer/widget.go" "$out"
set +e
out="$(run_gate_env "$repo" GITHUB_EVENT_NAME=push)"
rc=$?
set -e
check "guard: a push event on a merge commit still sees the move" 1 "$rc"
check_output "guard: push event names the moved path" "go/internal/reducer/widget.go" "$out"
rm -rf "$repo"

# A pull_request run whose HEAD has one parent is not the merge ref. Its first
# parent is the branch's own previous commit, which already carries the move.
repo="$(new_repo)"
git -C "$repo" branch -M main
git -C "$repo" update-ref refs/remotes/origin/main HEAD
git -C "$repo" checkout -q -b feature
mkdir -p "$repo/go/internal/reducer/widgetfam"
git -C "$repo" mv go/internal/reducer/widget.go go/internal/reducer/widgetfam/widget.go
git -C "$repo" commit -qm "feature moves widget"
printf 'unrelated\n' >"$repo/docs/notes.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "feature follow-up"
set +e
out="$(run_gate_env "$repo" GITHUB_EVENT_NAME=pull_request GITHUB_BASE_REF=main)"
rc=$?
set -e
check "guard: a single-parent HEAD on a pull request still sees the move" 1 "$rc"
check_output "guard: single-parent HEAD names the moved path" "go/internal/reducer/widget.go" "$out"
rm -rf "$repo"

# 12. SEGMENT BOUNDARY. Moving go/cmd/<tool>/foo.go to
#     go/tools/internal/devcmd/<tool>/foo.go makes the unprefixed vacated needle
#     "cmd/<tool>/foo.go" a substring of the repointed path
#     "go/tools/internal/devcmd/<tool>/foo.go". The gate must require a left
#     path-segment boundary so repointed references pass while genuinely
#     dangling "go/cmd/<tool>/foo.go" or "cmd/<tool>/foo.go" references fail.
repo="$(new_repo)"
mkdir -p "$repo/go/cmd/demo"
printf 'package main\n' >"$repo/go/cmd/demo/run.go"
printf 'See go/cmd/demo/run.go and cmd/demo/run.go\n' >"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add cmd demo"
base_sha="$(git -C "$repo" rev-parse HEAD)"
mkdir -p "$repo/go/tools/internal/devcmd/demo"
git -C "$repo" mv go/cmd/demo/run.go go/tools/internal/devcmd/demo/run.go
printf 'See go/tools/internal/devcmd/demo/run.go and internal/devcmd/demo/run.go\n' >"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "move cmd demo to internal/devcmd"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$base_sha" 2>&1)"
rc=$?
set -e
check "segment boundary: repointed devcmd path does not falsely match vacated cmd path" 0 "$rc"
printf 'Stale: go/cmd/demo/run.go\n' >>"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "reintroduce stale go/cmd reference"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$base_sha" 2>&1)"
rc=$?
set -e
check "segment boundary: genuine go/cmd reference still fails" 1 "$rc"
check_output "segment boundary: names the moved go/cmd path" "go/cmd/demo/run.go" "$out"
rm -rf "$repo"

# 13. DOWNWARD SUFFIX MOVE. Moving go/cmd/demo/run.go to
#     go/tools/cmd/demo/run.go embeds the vacated needle "cmd/demo/run.go"
#     as a path-segment suffix of the target, so a repointed reference must
#     pass — but a line mixing the repointed path AND a stale copy must fail.
repo="$(new_repo)"
mkdir -p "$repo/go/cmd/demo"
printf 'package main\n' >"$repo/go/cmd/demo/run.go"
printf 'See go/cmd/demo/run.go\n' >"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add cmd demo run"
base_sha="$(git -C "$repo" rev-parse HEAD)"
mkdir -p "$repo/go/tools/cmd/demo"
git -C "$repo" mv go/cmd/demo/run.go go/tools/cmd/demo/run.go
printf 'See go/tools/cmd/demo/run.go\n' >"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "move cmd demo down to go/tools"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$base_sha" 2>&1)"
rc=$?
set -e
check "downward suffix: repointed go/tools path passes" 0 "$rc"
printf 'See go/tools/cmd/demo/run.go and go/cmd/demo/run.go\n' >"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "mix repointed and stale on one line"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$base_sha" 2>&1)"
rc=$?
set -e
check "downward suffix: mixed stale plus repointed on one line fails" 1 "$rc"
check_output "downward suffix: mixed line names the stale path" "go/cmd/demo/run.go" "$out"
rm -rf "$repo"

# 14. UPWARD MOVE (no suffix embedding). Moving go/tools/cmd/demo/run.go up
#     to go/cmd/demo/run.go: the target does NOT embed the vacated needle
#     "tools/cmd/demo/run.go", so stripping the target from a dangling
#     "go/tools/cmd/demo/run.go" reference must not make it pass.
repo="$(new_repo)"
mkdir -p "$repo/go/tools/cmd/demo"
printf 'package main\n' >"$repo/go/tools/cmd/demo/run.go"
printf 'See go/tools/cmd/demo/run.go\n' >"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add tools cmd demo run"
base_sha="$(git -C "$repo" rev-parse HEAD)"
mkdir -p "$repo/go/cmd/demo"
git -C "$repo" mv go/tools/cmd/demo/run.go go/cmd/demo/run.go
git -C "$repo" commit -qm "move tools cmd demo up to go/cmd"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$base_sha" 2>&1)"
rc=$?
set -e
check "upward move: dangling go/tools reference fails" 1 "$rc"
check_output "upward move: names the dangling go/tools path" "go/tools/cmd/demo/run.go" "$out"
printf 'See go/cmd/demo/run.go\n' >"$repo/docs/guide.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "repoint upward move"
set +e
out="$(cd "$repo" && ./scripts/verify/moved-file-refs.sh --base "$base_sha" 2>&1)"
rc=$?
set -e
check "upward move: repointed go/cmd path passes" 0 "$rc"
rm -rf "$repo"

# 15. DEFAULT REFERRER EXCLUSIONS (#13612), Go vacated path. Each approved
#     historical location passes with no allowlist entry; each location the
#     ruling keeps in scope still fails. case_go_referrer (harness) leaves
#     exactly one live referrer per case and asserts the scan ran, so a
#     pass cannot be vacuous. Case 1 above is the active-docs control.
case_go_referrer 0 "CHANGELOG.md" "excluded: root CHANGELOG.md referrer passes"
case_go_referrer 0 "a/b/CHANGELOG.md" "excluded: nested CHANGELOG.md referrer passes"
case_go_referrer 0 "testdata/golden.json" "excluded: top-level testdata referrer passes"
case_go_referrer 0 "tests/fixtures/sample.txt" "excluded: tests/fixtures referrer passes"
case_go_referrer 0 "examples/demo/fixtures/sample.txt" "excluded: examples fixtures referrer passes"
case_go_referrer 0 "go/tools/internal/replay/parserfixture/testdata/fixtures/sample.txt" "excluded: replay parserfixture fixtures referrer passes"
case_go_referrer 0 "specs/agents-invariant-audit/ledger.tsv" "excluded: agents invariant audit referrer passes"
case_go_referrer 0 "go/internal/storage/postgres/migrations/001_widget.sql" "excluded: applied migration referrer passes"
case_go_referrer 0 "docs/internal/gates/proofofvalue-evidence/issue-1.json" "excluded: proof-of-value evidence referrer passes"
case_go_referrer 1 "go/internal/storage/postgres/fixtures/fixtures.go" "in scope: active postgres fixtures Go package referrer still fails"
case_go_referrer 1 "scripts/tests/fixtures/skopeo.sh" "in scope: script stub under scripts/ci/fixtures still fails"
case_go_referrer 1 "docs/guide.md" "in scope: active docs referrer still fails"
case_go_referrer 1 "go/internal/storage/postgres/migrations/README.md" "in scope: non-sql migrations doc referrer still fails"
case_go_referrer 1 "specs/baselines/go-deadcode-baseline.v1.txt" "in scope: deadcode baseline referrer still fails"
case_go_referrer 1 "go/pkg/testdata/sample.txt" "in scope: nested go testdata referrer still fails"
case_go_referrer 1 "docs/internal/design/note.md" "in scope: internal design referrer still fails"
case_go_referrer 1 "specs/ci/live-tests.d/case.txt" "in scope: live-tests.d referrer still fails"

# Markdown-path cases (11-11d) live in test-verify-moved-file-refs-md.sh.

mirror_finish "test-verify-moved-file-refs"
