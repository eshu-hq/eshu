#!/usr/bin/env bash
#
# test-verify-moved-file-refs-md.sh - Markdown-path mirror cases for
# verify-moved-file-refs.sh (#11532).
#
# A link to a vacated .md file is usually a same-directory basename
# ([text](sibling.md)), which a full-path grep never matches. These cases pin
# the basename sweep: deletion with a dead link fails, a dropped link passes
# through the scan (not the early exit), and a rename that keeps the basename
# plus a correct relative repoint passes because the line already resolves to
# the live target. Shared builders live in
# lib/test-verify-moved-file-refs-harness.sh.
#
# Runs without Postgres, NornicDB, or a Go build.
set -euo pipefail

# shellcheck source=scripts/lib/test-verify-moved-file-refs-harness.sh
. "$(cd "$(dirname "$0")" && pwd)/lib/test-verify-moved-file-refs-harness.sh"

# 11. MD VACATED (#11532): the branch deletes a .md file while a same-directory
#     .md link still names its basename. Full-path grep never matches a
#     same-dir `[text](sibling.md)` link, so this is the shape no gate caught.
repo="$(new_repo)"
printf '# probe target\n' >"$repo/docs/probe-target.md"
printf 'See [the probe](probe-target.md) for details.\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add md probe pair"
root="$(git -C "$repo" rev-parse HEAD)"
git -C "$repo" rm -q docs/probe-target.md
git -C "$repo" commit -qm "delete probe target"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "fails when a branch deletes a referenced md file" 1 "$rc"
check_output "names the md referencing site" "docs/probe-ref.md" "$out"
check_output "names the vacated md path" "docs/probe-target.md" "$out"

# 11b. CONTROL: dropping the dead link makes the same branch clean, so case 11
#      passing cannot mean the gate fires on every md deletion. The base is
#      pinned at the pre-delete commit so the run reaches the scan (proving a
#      one-path vacated set with no hits) instead of exiting through the
#      vacates-nothing early return, which would prove nothing about over-firing.
printf 'The probe target is gone; see the widget family instead.\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "drop the dead md link"
set +e
out="$(cd "$repo" && ./scripts/verify-moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "passes once the dead md link is dropped" 0 "$rc"
check_output "reached the scan with one vacated md path" "1 vacated path" "$out"
rm -rf "$repo"

# 11c. Rename that keeps the basename plus a correct relative repoint must NOT
#      fail: the line names the vacated basename but resolves to the live
#      target, so reporting it would falsely claim it resolves to nothing.
repo="$(new_repo)"
printf '# probe target\n' >"$repo/docs/probe-target.md"
printf 'See [the probe](probe-target.md) for details.\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add md probe pair"
root="$(git -C "$repo" rev-parse HEAD)"
mkdir -p "$repo/docs/probe-sub"
git -C "$repo" mv docs/probe-target.md docs/probe-sub/probe-target.md
printf 'See [the probe](probe-sub/probe-target.md) for details.\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "move probe target and repoint"
set +e
out="$(cd "$repo" && ./scripts/verify-moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "passes when a rename keeps the basename with a correct repoint" 0 "$rc"
check_output "reached the scan with one vacated md path" "1 vacated path" "$out"
rm -rf "$repo"

# 11d. CONTROL for 11c: the same rename with the dead link left behind still
#      fails, so 11c passing cannot mean renames are invisible to the gate.
repo="$(new_repo)"
printf '# probe target\n' >"$repo/docs/probe-target.md"
printf 'See [the probe](probe-target.md) for details.\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add md probe pair"
mkdir -p "$repo/docs/probe-sub"
git -C "$repo" mv docs/probe-target.md docs/probe-sub/probe-target.md
git -C "$repo" add -A
git -C "$repo" commit -qm "move probe target without repoint"
set +e
out="$(run_gate "$repo")"
rc=$?
set -e
check "fails when a rename leaves the dead md link" 1 "$rc"
check_output "names the md referencing site after a rename" "docs/probe-ref.md" "$out"
check_output "names the rename repoint target" "docs/probe-sub/probe-target.md" "$out"
rm -rf "$repo"

# 11e. Rename outside docs/public/ repointed via the repo GitHub blob URL or
#      exact backticked repo path must pass (MkDocs forbids relative links
#      outside docs_dir).
repo="$(new_repo)"
printf '# probe target\n' >"$repo/docs/probe-target.md"
printf 'See [the probe](probe-target.md) for details.\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add md probe pair"
root="$(git -C "$repo" rev-parse HEAD)"
mkdir -p "$repo/docs/internal/gates"
git -C "$repo" mv docs/probe-target.md docs/internal/gates/probe-target.md
printf 'See [the probe](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/probe-target.md#details) (`docs/internal/gates/probe-target.md`).\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "move probe target and repoint via GitHub blob URL"
set +e
out="$(cd "$repo" && ./scripts/verify-moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "passes when a rename repoints via the exact repo GitHub blob URL" 0 "$rc"
check_output "reached the scan with one vacated md path" "1 vacated path" "$out"

# 11f. CONTROL for 11e: a GitHub blob URL still pointing at the OLD path must
#      fail closed.
printf 'See [the probe](https://github.com/eshu-hq/eshu/blob/main/docs/probe-target.md).\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "stale GitHub blob URL pointing at old path"
set +e
out="$(cd "$repo" && ./scripts/verify-moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "fails when a GitHub blob URL still points at the old path" 1 "$rc"
check_output "names the stale GitHub blob referrer" "docs/probe-ref.md" "$out"

# 11g. CONTROL for 11e: a backticked new target on the same line must never
#      mask a co-located stale relative link.
printf 'See [the probe](probe-target.md) (moved to `docs/internal/gates/probe-target.md`).\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "stale relative link alongside backticked new path"
set +e
out="$(cd "$repo" && ./scripts/verify-moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "fails when a stale relative link co-occurs with a backticked new path" 1 "$rc"
check_output "names the mixed stale-relative+backtick referrer" "docs/probe-ref.md" "$out"

# 11h. CONTROL for 11e: a valid GitHub blob URL on the same line must never
#      mask a co-located stale relative link.
printf 'See [old](probe-target.md) and [new](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/probe-target.md).\n' >"$repo/docs/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "stale relative link alongside valid blob URL"
set +e
out="$(cd "$repo" && ./scripts/verify-moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "fails when a stale relative link co-occurs with a valid blob URL" 1 "$rc"
check_output "names the mixed stale-relative+blob referrer" "docs/probe-ref.md" "$out"
rm -rf "$repo"

# 12. DEFAULT REFERRER EXCLUSIONS (#13612), Markdown vacated path. Mirror of
#     the Go-path section in test-verify-moved-file-refs.sh: each approved
#     historical location passes with no allowlist entry (full-path sweep),
#     and each in-scope location still fails.
case_md_referrer 0 "CHANGELOG.md" "md excluded: root CHANGELOG.md referrer passes"
case_md_referrer 0 "a/b/CHANGELOG.md" "md excluded: nested CHANGELOG.md referrer passes"
case_md_referrer 0 "testdata/note.md" "md excluded: top-level testdata referrer passes"
case_md_referrer 0 "tests/fixtures/note.md" "md excluded: tests/fixtures referrer passes"
case_md_referrer 0 "examples/demo/fixtures/note.md" "md excluded: examples fixtures referrer passes"
case_md_referrer 0 "go/tools/internal/replay/parserfixture/testdata/fixtures/note.md" "md excluded: replay parserfixture fixtures referrer passes"
case_md_referrer 0 "specs/agents-invariant-audit/note.md" "md excluded: agents invariant audit referrer passes"
case_md_referrer 0 "go/internal/storage/postgres/migrations/001_widget.sql" "md excluded: applied migration referrer passes"
case_md_referrer 0 "docs/internal/gates/proofofvalue-evidence/issue-1.json" "md excluded: proof-of-value evidence referrer passes"
case_md_referrer 1 "go/internal/storage/postgres/fixtures/README.md" "md in scope: active postgres fixtures README still fails"
case_md_referrer 1 "docs/guide.md" "md in scope: active docs referrer still fails"
case_md_referrer 1 "go/internal/storage/postgres/migrations/README.md" "md in scope: non-sql migrations doc referrer still fails"
case_md_referrer 1 "specs/baselines/go-deadcode-baseline.v1.txt" "md in scope: deadcode baseline referrer still fails"
case_md_referrer 1 "go/pkg/testdata/note.txt" "md in scope: nested go testdata referrer still fails"
case_md_referrer 1 "docs/internal/design/note.md" "md in scope: internal design referrer still fails"
case_md_referrer 1 "specs/ci/live-tests.d/case.txt" "md in scope: live-tests.d referrer still fails"

# 12b. BASENAME SWEEP exclusion: a same-directory .md link inside an
#      excluded tree must not fire either, so vacate a file inside
#      proofofvalue-evidence/ and leave a same-dir basename link there.
#      The control (the same shape under docs/) is case 11 above.
repo="$(new_repo)"
mkdir -p "$repo/docs/internal/gates/proofofvalue-evidence"
printf '# evidence target\n' >"$repo/docs/internal/gates/proofofvalue-evidence/probe-target.md"
printf 'See [the probe](probe-target.md) for details.\n' >"$repo/docs/internal/gates/proofofvalue-evidence/probe-ref.md"
git -C "$repo" add -A
git -C "$repo" commit -qm "add evidence md probe pair"
root="$(git -C "$repo" rev-parse HEAD)"
git -C "$repo" rm -q docs/internal/gates/proofofvalue-evidence/probe-target.md
git -C "$repo" commit -qm "delete evidence probe target"
set +e
out="$(cd "$repo" && ./scripts/verify-moved-file-refs.sh --base "$root" 2>&1)"
rc=$?
set -e
check "excluded: same-dir basename link in proof-of-value evidence passes" 0 "$rc"
check_output "reached the scan with one vacated md path" "1 vacated path" "$out"
rm -rf "$repo"

mirror_finish "test-verify-moved-file-refs-md"
