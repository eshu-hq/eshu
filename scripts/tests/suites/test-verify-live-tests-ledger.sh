#!/usr/bin/env bash
# Static test for the live-test ledger (#6784): the verify script, the
# committed specs/live-tests.v1.yaml, and a seeded RED/GREEN pair proving
# the validator fails on a planted violation and passes on the clean tree.
# Fast, credential-free, Docker-free, network-free.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
script="${repo_root}/scripts/verify/live-tests-ledger.sh"
ledger="${repo_root}/specs/live-tests.v1.yaml"
flat_ledger="$(mktemp)"
# #8673: keep fixture repos out of the host git-ai daemon's Trace2 tracking.
# The daemon keys on its Trace2 socket env; any git process that emits to it
# teaches the daemon the fixture path (fixtures and their gate runs inherit
# this env). GIT_TRACE2_EVENT=0 disables the event stream (same convention as
# test-verify-moved-file-refs.sh); PERF likewise. Teardown retries stay as
# belt-and-braces.
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -f "${flat_ledger}" "${flat_ledger}.again"' EXIT

fail() {
	printf 'test-verify-live-tests-ledger: %s\n' "$*" >&2
	exit 1
}

pin_fixture_legacy() {
	python3 - "$1" <<'EOF'
import hashlib
from pathlib import Path
import re
import sys

path = Path(sys.argv[1])
text = path.read_text()
scheduled = sorted(re.findall(r"(?m)^  - file: (\S+)\n    tag: .*\n    class: scheduled$", text))
digest = hashlib.sha256("".join(f"{name}\n" for name in scheduled).encode()).hexdigest()
text = re.sub(r"(?m)^  count: \d+$", f"  count: {len(scheduled)}", text, count=1)
text = re.sub(r"(?m)^  sha256: [0-9a-f]{64}$", f"  sha256: {digest}", text, count=1)
path.write_text(text)
EOF
}

[[ "$(wc -l <"${BASH_SOURCE[0]}" | tr -d '[:space:]')" -lt 500 ]] ||
	fail "test script must stay under 500 lines"
[[ -x "${script}" ]] || fail "verify script missing or not executable"
[[ -f "${ledger}" ]] || fail "ledger missing"
python3 "${repo_root}/scripts/lib/live_tests_registry.py" flatten "${ledger}" >"${flat_ledger}" ||
	fail "fragment loading failed"
python3 "${repo_root}/scripts/lib/live_tests_registry.py" flatten "${ledger}" >"${flat_ledger}.again" ||
	fail "second fragment loading failed"
cmp -s "${flat_ledger}" "${flat_ledger}.again" || fail "flattening is not deterministic"
rm -f "${flat_ledger}.again"
ledger="${flat_ledger}"
python3 "${repo_root}/scripts/tests/suites/test-live-tests-registry.py" ||
	fail "fragment loader contract failed"
python3 "${repo_root}/scripts/tests/suites/test-live-tests-proof-enum.py" ||
	fail "proof-file enumeration mirror failed"

# ── GREEN: the committed ledger validates on the clean tree ──────────────
out="$("${script}")" || fail "validator failed on the clean tree"
[[ "${out}" =~ ^live-tests\ ledger\ ok:\ [1-9][0-9]*\ rows,\ [1-9][0-9]*\ live\ files\ classified$ ]] ||
	fail "unexpected validator output: ${out}"

# A scheduled row outside this ledger's verified runner mapping belongs to a
# frozen, reviewed legacy inventory. Reclassifying a CI row must not expand
# that inventory, even though the file and reason still look valid.
legacy_probe="$(mktemp -d)"
trap 'rm -rf "${legacy_probe}"; rm -f "${flat_ledger}"' EXIT
awk 'BEGIN { changed = 0 } /^    class: ci$/ && !changed { $0 = "    class: scheduled"; changed = 1 } { print }' \
	"${ledger}" >"${legacy_probe}/added-scheduled.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/added-scheduled.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted an added unowned scheduled row"
fi

# An unchanged total count is not enough: swapping a legacy row for a
# different file also needs an explicit ownership review.
awk '/^    class: ci$/ && !added { print "    class: scheduled"; added = 1; next } /^    class: scheduled$/ && added && !removed { print "    class: ci"; removed = 1; next } { print }' \
	"${ledger}" >"${legacy_probe}/replaced-scheduled.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/replaced-scheduled.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted a same-count legacy inventory replacement"
fi

awk '/^legacy_scheduled_exemptions:$/ { drop = 1; next } drop && /^  sha256: / { drop = 0; next } !drop { print }' \
	"${ledger}" >"${legacy_probe}/missing-owner.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/missing-owner.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted a missing legacy owner and tracking issue"
fi

# The planted wrong count derives from the committed one, so the seed keeps
# failing after a legitimate re-pin (a hardcoded 571->572 seed rots the day
# the inventory grows, as #7347 proved: the committed count moved to 572 and
# the hardcoded seed became a no-op the validator rightly accepted).
awk '/^  count: [0-9][0-9]*$/ { print "  count: " ($2 + 1); next } { print }' \
	"${ledger}" >"${legacy_probe}/wrong-count.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/wrong-count.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted a wrong legacy exemption count"
fi

# Same derivation for the digest: the flattened ledger carries exactly one
# two-space sha256 line, so replacing it always plants a wrong digest.
awk '/^  sha256: [0-9a-f][0-9a-f]*$/ && !changed { print "  sha256: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"; changed = 1; next } { print }' \
	"${ledger}" >"${legacy_probe}/wrong-digest.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/wrong-digest.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted a wrong legacy exemption digest"
fi

awk '/^    runner: live-postgres-readiness$/ && !changed { print "    runner: not-a-runner"; changed = 1; next } { print }' \
	"${ledger}" >"${legacy_probe}/wrong-runner.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/wrong-runner.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted a PostgreSQL row with an unknown runner"
fi

# The integration-tag exception belongs only to the exact migration files.
# Its dedicated runner and tag cannot be reassigned by editing one field.
awk '
  /^  - file: go\/internal\/storage\/postgres\/schema_fixture_connection_guard_security_live_test.go$/ { selected = 1 }
  selected && /^    runner: live-postgres-migrations$/ { $0 = "    runner: wrong-runner"; selected = 0 }
  { print }
' "${ledger}" >"${legacy_probe}/wrong-migration-runner.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/wrong-migration-runner.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted an unknown migration runner"
fi
awk '
  /^  - file: go\/internal\/storage\/postgres\/schema_fixture_connection_guard_security_live_test.go$/ { selected = 1 }
  selected && /^    tag: integration$/ { $0 = "    tag: ~"; selected = 0 }
  { print }
' "${ledger}" >"${legacy_probe}/wrong-migration-tag.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/wrong-migration-tag.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted an untagged migration row"
fi

# A row whose reason says Neo4j-only must pin backends: neo4j (#13842). An
# omitted line defaults to both, so a row inserted between a reason and its
# backends line would silently widen the target.
awk '
  /^  - file: go\/internal\/reducer\/rulepack\/aws_wave0b_neo4j_live_test.go$/ { selected = 1 }
  selected && /^    backends: neo4j$/ { selected = 0; next }
  { print }
' "${ledger}" >"${legacy_probe}/detached-backends.yaml"
if cmp -s "${ledger}" "${legacy_probe}/detached-backends.yaml"; then
	fail "detached-backends probe changed nothing"
fi
if detached_err="$(REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/detached-backends.yaml" "${script}" 2>&1)"; then
	fail "validator accepted a Neo4j-only row with no backends pin"
fi
[[ "${detached_err}" == *"Neo4j-only"* ]] || fail "detached-backends rejection names no Neo4j-only cause: ${detached_err}"

awk '/^    class: scheduled$/ && !changed { print "    class: postgres_ci"; changed = 1; next } { print }' \
	"${ledger}" >"${legacy_probe}/unowned-promotion.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/unowned-promotion.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted a legacy promotion with no runner or inventory shrink"
fi
rm -r "${legacy_probe}"
trap 'rm -f "${flat_ledger}"' EXIT

# ── RED: a planted unclassified live test fails ──────────────────────────
fixture="$(mktemp -d)"
trap 'rm -rf "${fixture}"; rm -f "${flat_ledger}"' EXIT
mkdir -p "${fixture}/go/orphan"
printf 'package orphan\n' >"${fixture}/go/orphan/orphan_live_test.go"
git -C "${fixture}" init -q && git -C "${fixture}" add go/orphan/orphan_live_test.go
cp "${ledger}" "${fixture}/ledger.yaml"
if REPO_ROOT="${fixture}" LEDGER_PATH="${fixture}/ledger.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a planted unclassified live test"
fi

# ── RED: a blank reason fails ────────────────────────────────────────────
cp "${ledger}" "${fixture}/ledger-blank.yaml"
python3 - "${fixture}/ledger-blank.yaml" <<'EOF'
import sys
path = sys.argv[1]
text = open(path).read()
old = "    reason: deterministic seeded answer-truth proof; runs on both backends in the live-backend CI job"
assert text.count(old) >= 1, "anchor reason not found"
open(path, "w").write(text.replace(old, "    reason: ", 1))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-blank.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a planted blank reason"
fi

# ── RED: a mid-string unquoted '#' fails (#7425) ──────────────────────────
# A YAML `#` after whitespace opens a comment: the regex sees the full line
# while a real parser silently truncates it, so the validator must fail loud.
cp "${ledger}" "${fixture}/ledger-truncated.yaml"
python3 - "${fixture}/ledger-truncated.yaml" <<'EOF'
import sys
path = sys.argv[1]
text = open(path).read()
old = "    reason: deterministic seeded answer-truth proof; runs on both backends in the live-backend CI job"
assert text.count(old) >= 1, "anchor reason not found"
new = "    reason: deterministic seeded answer-truth proof #planted truncation for issue 7425"
open(path, "w").write(text.replace(old, new, 1))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-truncated.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a planted unquoted '#' truncation"
fi
trunc_err="$(REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-truncated.yaml" "${script}" 2>&1)" || true
[[ "${trunc_err}" == *"unquoted '#'"* ]] || fail "truncation rejection names no cause: ${trunc_err}"

# ── RED: a leading unquoted '#' fails (#7425) ─────────────────────────────
# `reason: #...` parses as null under YAML, which the blank-reason gate
# would miss because the regex still sees text.
cp "${ledger}" "${fixture}/ledger-nullhash.yaml"
python3 - "${fixture}/ledger-nullhash.yaml" <<'EOF'
import sys
path = sys.argv[1]
text = open(path).read()
old = "    reason: deterministic seeded answer-truth proof; runs on both backends in the live-backend CI job"
assert text.count(old) >= 1, "anchor reason not found"
open(path, "w").write(text.replace(old, "    reason: #planted null for issue 7425", 1))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-nullhash.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a planted leading '#' null"
fi
null_err="$(REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-nullhash.yaml" "${script}" 2>&1)" || true
[[ "${null_err}" == *"unquoted '#'"* ]] || fail "null rejection names no cause: ${null_err}"

# ── RED: a retired row naming a still-live file fails ────────────────────
cp "${ledger}" "${fixture}/ledger-retired-live.yaml"
python3 - "${fixture}/ledger-retired-live.yaml" <<'EOF'
import sys
path = sys.argv[1]
text = open(path).read()
old = "    class: scheduled"
assert text.count(old) >= 1, "anchor class not found"
open(path, "w").write(text.replace(old, "    class: retired", 1))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-retired-live.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a retired row naming a still-live file"
fi

# ── GREEN: a retired row naming an existing, repaired file passes ─────────
calm="$(mktemp -d "${repo_root}/go/ledger-calm-XXXXXX")"
calm_rel="${calm#${repo_root}/}"
trap 'rm -rf "${fixture}" "${calm}"; rm -f "${flat_ledger}"' EXIT
printf 'package calm\n' >"${calm}/calm_live_test.go"
printf 'package calm\n\nimport "testing"\n\nfunc TestCalm(t *testing.T) {}\n' >"${calm}/calm_test.go"
cp "${ledger}" "${calm}/ledger.yaml"
printf '  - file: %s/calm_live_test.go\n    tag: ~\n    class: scheduled\n    reason: fixture live proof\n' "${calm_rel}" >>"${calm}/ledger.yaml"
printf '  - file: %s/calm_test.go\n    tag: ~\n    class: retired\n    reason: repaired in fixture commit; live gate removed so it is no longer a live proof\n' "${calm_rel}" >>"${calm}/ledger.yaml"
pin_fixture_legacy "${calm}/ledger.yaml"
REPO_ROOT="${repo_root}" LEDGER_PATH="${calm}/ledger.yaml" "${script}" >/dev/null 2>&1 ||
	fail "validator failed on a repaired-file retired row"

# ── RED: a row naming a missing file fails ───────────────────────────────
cp "${calm}/ledger.yaml" "${fixture}/ledger-stale.yaml"
python3 - "${fixture}/ledger-stale.yaml" "${calm_rel}" <<'EOF'
import sys
path = sys.argv[1]
root = sys.argv[2]
text = open(path).read()
text += f"  - file: {root}/gone_live_test.go\n    tag: ~\n    class: scheduled\n    reason: planted stale row\n"
open(path, "w").write(text)
EOF
pin_fixture_legacy "${fixture}/ledger-stale.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-stale.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a row naming a missing file"
fi

# ── RED: an unknown class fails ──────────────────────────────────────────
cp "${ledger}" "${fixture}/ledger-badclass.yaml"
python3 - "${fixture}/ledger-badclass.yaml" <<'EOF'
import sys
path = sys.argv[1]
text = open(path).read()
old = "    class: scheduled"
assert text.count(old) >= 1, "anchor class not found"
open(path, "w").write(text.replace(old, "    class: eventually", 1))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-badclass.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with an unknown class"
fi

# ── RED: an invalid backends pin fails ─────────────────────────────────
cp "${ledger}" "${fixture}/ledger-badbackends.yaml"
python3 - "${fixture}/ledger-badbackends.yaml" <<'EOF'
import sys
path = sys.argv[1]
lines = open(path).read().splitlines(keepends=True)
start = lines.index("tests:\n")
idx = next(i for i, l in enumerate(lines) if i > start and l.startswith("    reason: "))
lines.insert(idx + 1, "    backends: oracle\n")
open(path, "w").write("".join(lines))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-badbackends.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with an invalid backends pin"
fi

# ── RED: a tag mismatch fails ────────────────────────────────────────────
cp "${ledger}" "${fixture}/ledger-badtag.yaml"
python3 - "${fixture}/ledger-badtag.yaml" <<'EOF'
import sys
path = sys.argv[1]
text = open(path).read()
old = "    tag: integration"
assert text.count(old) >= 1, "anchor tag not found"
open(path, "w").write(text.replace(old, "    tag: live_neo4j_answer_truth", 1))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-badtag.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a tag mismatch"
fi

# ── RED: a duplicate row fails ───────────────────────────────────────────
cp "${ledger}" "${fixture}/ledger-dupe.yaml"
python3 - "${fixture}/ledger-dupe.yaml" <<'EOF'
import sys
path = sys.argv[1]
lines = open(path).read().splitlines(keepends=True)
start = lines.index("tests:\n")
idx = next(i for i, l in enumerate(lines) if i > start and l.startswith("  - file: "))
block = lines[idx:idx + 4]
assert len(block) == 4 and block[1].startswith("    tag: "), "anchor row not found"
lines[idx:idx] = block
open(path, "w").write("".join(lines))
EOF
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-dupe.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a duplicate ledger row"
fi

# ── RED: a non-retired row for a repaired file fails ─────────────────────
cp "${calm}/ledger.yaml" "${fixture}/ledger-extra.yaml"
python3 - "${fixture}/ledger-extra.yaml" "${calm_rel}" <<'EOF'
import sys
path = sys.argv[1]
root = sys.argv[2]
text = open(path).read()
old = f"  - file: {root}/calm_test.go\n    tag: ~\n    class: retired"
assert text.count(old) == 1, "anchor retired row not found"
open(path, "w").write(text.replace(old, old.replace("class: retired", "class: scheduled"), 1))
EOF
pin_fixture_legacy "${fixture}/ledger-extra.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${fixture}/ledger-extra.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with a non-retired row naming a non-live file"
fi

# ── RED: a live-tagged Test func outside *_live_test.go fails ────────────
wild="$(mktemp -d "${repo_root}/go/ledger-wild-XXXXXX")"
wild_rel="${wild#${repo_root}/}"
trap 'rm -rf "${fixture}" "${calm}" "${wild}"; rm -f "${flat_ledger}"' EXIT
printf 'package wild\n' >"${wild}/wild_live_test.go"
printf '//go:build live_wild_probe\n\npackage wild\n\nimport "testing"\n\nfunc TestWild(t *testing.T) {}\n' >"${wild}/wild_test.go"
cp "${calm}/ledger.yaml" "${wild}/ledger.yaml"
printf '  - file: %s/wild_live_test.go\n    tag: ~\n    class: scheduled\n    reason: fixture live proof\n' "${wild_rel}" >>"${wild}/ledger.yaml"
pin_fixture_legacy "${wild}/ledger.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${wild}/ledger.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator passed with an unclassified nonstandard live file"
fi
rm -r "${wild}"

# A new proof with explicit PostgreSQL ownership is permitted without
# expanding the closed legacy exemption set.
printf 'package calm\n' >"${calm}/new_live_test.go"
cp "${calm}/ledger.yaml" "${calm}/owned.yaml"
printf '  - file: %s/new_live_test.go\n    tag: ~\n    class: postgres_ci\n    reason: fixture PostgreSQL proof with verified runner\n    runner: live-postgres-readiness\n' "${calm_rel}" >>"${calm}/owned.yaml"
REPO_ROOT="${repo_root}" LEDGER_PATH="${calm}/owned.yaml" "${script}" >/dev/null 2>&1 ||
	fail "validator rejected a newly owned PostgreSQL proof"

# A deliberate promotion removes the former legacy file from the frozen
# inventory and re-pins its count/digest; it must keep its own runner.
python3 - "${calm}/owned.yaml" "${calm}/promoted.yaml" "${calm_rel}" <<'EOF'
from pathlib import Path
import sys

source, target, root = map(Path, sys.argv[1:])
text = source.read_text()
old = f"  - file: {root}/calm_live_test.go\n    tag: ~\n    class: scheduled\n    reason: fixture live proof\n"
new = old.replace("class: scheduled", "class: postgres_ci") + "    runner: live-postgres-readiness\n"
assert text.count(old) == 1
target.write_text(text.replace(old, new))
EOF
pin_fixture_legacy "${calm}/promoted.yaml"
REPO_ROOT="${repo_root}" LEDGER_PATH="${calm}/promoted.yaml" "${script}" >/dev/null 2>&1 ||
	fail "validator rejected a reviewed shrink of the legacy exemption set"

# A new file cannot enroll under retired runner: backend-conformance-nornicdb
# to bypass active CI runners or legacy exemption pinning.
cp "${calm}/ledger.yaml" "${calm}/rogue-nornic.yaml"
printf '  - file: %s/new_live_test.go\n    tag: ~\n    class: dedicated_ci\n    reason: rogue nornic enrollment\n    runner: backend-conformance-nornicdb\n    backends: nornicdb\n' "${calm_rel}" >>"${calm}/rogue-nornic.yaml"
rogue_nornic_out=""
if rogue_nornic_out="$(REPO_ROOT="${repo_root}" LEDGER_PATH="${calm}/rogue-nornic.yaml" "${script}" 2>&1)"; then
	fail "validator accepted a new file enrolled under retired backend-conformance-nornicdb"
fi
printf '%s\n' "${rogue_nornic_out}" | rg --fixed-strings --quiet "enrolled historical" ||
	fail "rogue backend-conformance-nornicdb rejection missed expected reason: ${rogue_nornic_out}"

# The #12585 proof-file enumeration and its DSN fixture set run in
# scripts/tests/suites/test-live-tests-proof-enum.py, in a throwaway repo outside this tree.

# #10309: verify-live-tests-ledger.py pins the live sha256 of replay_tier_routes.py.
routes_sha="$(sha256sum "${repo_root}/scripts/lib/replay_tier_routes.py" | awk '{print $1}')"
rg --fixed-strings --quiet "${routes_sha}" "${repo_root}/scripts/verify/live-tests-ledger.py" ||
	fail "verify-live-tests-ledger.py does not pin current replay_tier_routes.py sha256 ${routes_sha}"

printf 'test-verify-live-tests-ledger: RED/GREEN pair passed\n'
