#!/usr/bin/env bash
# Static test for the live-test ledger (#6784): the verify script, the
# committed specs/live-tests.v1.yaml, and a seeded RED/GREEN pair proving
# the validator fails on a planted violation and passes on the clean tree.
# Fast, credential-free, Docker-free, network-free.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
script="${repo_root}/scripts/verify-live-tests-ledger.sh"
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
python3 "${repo_root}/scripts/test-live-tests-registry.py" ||
	fail "fragment loader contract failed"
python3 "${repo_root}/scripts/test-live-tests-proof-enum.py" ||
	fail "proof-file enumeration mirror failed"
python3 "${repo_root}/scripts/test-nornic-ledger-guard-boundary.py" ||
	fail "Nornic guard import boundary failed"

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
  /^  - file: go\/internal\/storage\/postgres\/migration_169_interruption_live_test.go$/ { selected = 1 }
  selected && /^    runner: live-postgres-migrations$/ { $0 = "    runner: wrong-runner"; selected = 0 }
  { print }
' "${ledger}" >"${legacy_probe}/wrong-migration-runner.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/wrong-migration-runner.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted an unknown migration runner"
fi
awk '
  /^  - file: go\/internal\/storage\/postgres\/migration_169_interruption_live_test.go$/ { selected = 1 }
  selected && /^    tag: integration$/ { $0 = "    tag: ~"; selected = 0 }
  { print }
' "${ledger}" >"${legacy_probe}/wrong-migration-tag.yaml"
if REPO_ROOT="${repo_root}" LEDGER_PATH="${legacy_probe}/wrong-migration-tag.yaml" "${script}" >/dev/null 2>&1; then
	fail "validator accepted an untagged migration row"
fi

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
open(path, "w").write(text.replace(old, "    tag: live_nornicdb_answer_truth", 1))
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

# ── #12585: the DSN cross-check fixture set, then the enumeration ─────────
# Every *_proof_test.go needs a ledger row or a non_dsn_proofs entry. The
# detector must flag exactly the DSN-gated fixtures, so declaring the others
# hermetic passes its cross-check.
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestCalmProof(t *testing.T) {\n\tif os.Getenv("ESHU_CALM_PROOF_DSN") == "" {\n\t\tt.Skip("set ESHU_CALM_PROOF_DSN to run the calm proof")\n\t}\n}\n' >"${calm}/calm_skip_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmConstProofDSNEnv = "ESHU_CALM_CONST_PROOF_DSN"\n\nfunc TestCalmConstProof(t *testing.T) {\n\t_ = os.Getenv(calmConstProofDSNEnv)\n}\n' >"${calm}/calm_const_proof_test.go"
printf 'package calm\n\nimport "testing"\n\nfunc TestCalmHermeticProof(t *testing.T) {}\n' >"${calm}/calm_hermetic_proof_test.go"
# Escape 1: the DSN read hides two calls deep in a same-directory helper file.
printf 'package calm\n\nimport "testing"\n\nfunc TestCalmHelperProof(t *testing.T) {\n\t_ = calmOpenSchema(t)\n}\n' >"${calm}/calm_helper_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc calmOpenSchema(t *testing.T) string {\n\tt.Helper()\n\treturn calmSchemaDSN()\n}\n\nfunc calmSchemaDSN() string { return os.Getenv("ESHU_CALM_SCHEMA_PROOF_DSN") }\n' >"${calm}/calm_schema_test.go"
# Escape 2: the skip message names no ESHU_ variable; the DSN is a helper call.
printf 'package calm\n\nfunc reducerDomainFairnessDSN() string { return "" }\n' >"${calm}/calm_config.go"
printf 'package calm\n\nimport "testing"\n\nfunc TestCalmQuietSkipProof(t *testing.T) {\n\tdsn := reducerDomainFairnessDSN()\n\tif dsn == "" {\n\t\tt.Skip("no database configured")\n\t}\n}\n' >"${calm}/calm_quiet_skip_proof_test.go"
# Stay out: a DSN named only in a comment, and a proof file with no Test func.
printf 'package calm\n\nimport "testing"\n\n// No ESHU_CALM_PROOF_DSN is read here.\nfunc TestCalmCommentProof(t *testing.T) {\n\tt.Skip("short mode")\n}\n' >"${calm}/calm_comment_proof_test.go"
printf 'package calm\n\nimport "testing"\n\nfunc calmProofSetup(t *testing.T) string { return calmOpenSchema(t) }\n' >"${calm}/calm_setup_proof_test.go"
# Escape 3: the read and skip live in a repo-internal imported package's
# non-test file, one call past the exported entry point.
mkdir -p "${calm}/calmproof"
printf 'package calmproof\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst EnvName = "ESHU_CALM_XCONST_PROOF_DSN"\n\nfunc Label() string { return "calm" }\n\nfunc Open(t testing.TB) string { return lookup(t) }\n\nfunc lookup(t testing.TB) string {\n\tv := os.Getenv("ESHU_CALM_XPKG_PROOF_DSN")\n\tif v == "" {\n\t\tt.Skip("no database configured")\n\t}\n\treturn v\n}\n' >"${calm}/calmproof/calmproof.go"
calm_import="github.com/eshu-hq/eshu/${calm_rel}/calmproof"
printf 'package calm\n\nimport (\n\t"testing"\n\n\t"%s"\n)\n\nfunc TestCalmXpkgProof(t *testing.T) {\n\t_ = calmproof.Open(t)\n}\n' "${calm_import}" >"${calm}/calm_xpkg_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n\n\t"%s"\n)\n\nfunc TestCalmXconstProof(t *testing.T) {\n\t_ = os.Getenv(calmproof.EnvName)\n}\n' "${calm_import}" >"${calm}/calm_xconst_proof_test.go"
printf 'package calm\n\nimport (\n\t"testing"\n\n\t"%s"\n)\n\nfunc TestCalmXpkgLabelProof(t *testing.T) {\n\t_ = calmproof.Label()\n}\n' "${calm_import}" >"${calm}/calm_xpkg_label_proof_test.go"
# Escape 4: a same-directory non-test helper, and a const whose value names DSN.
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmValueEnv = "ESHU_CALM_VALUE_PROOF_DSN"\n\nfunc calmConnect(t *testing.T) string {\n\tv := os.Getenv("ESHU_CALM_NONTEST_PROOF_DSN")\n\tif v == "" {\n\t\tt.Skip("no database configured")\n\t}\n\treturn v\n}\n' >"${calm}/calm_db.go"
printf 'package calm\n\nimport "testing"\n\nfunc TestCalmNontestProof(t *testing.T) {\n\t_ = calmConnect(t)\n}\n' >"${calm}/calm_nontest_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestCalmValueProof(t *testing.T) {\n\t_ = os.Getenv(calmValueEnv)\n}\n' >"${calm}/calm_value_proof_test.go"
# Escape 5: a multi-line Test signature, and an env name built by a nested call.
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestCalmMultilineProof(\n\tt *testing.T,\n) {\n\tif os.Getenv("ESHU_CALM_MULTILINE_PROOF_DSN") == "" {\n\t\tt.Skip("no database configured")\n\t}\n}\n' >"${calm}/calm_multiline_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc calmEnvPrefix() string { return "ESHU_CALM_NESTED_PROOF" }\n\nfunc TestCalmNestedProof(t *testing.T) {\n\t_ = os.Getenv(calmEnvPrefix() + "_DSN")\n}\n' >"${calm}/calm_nested_proof_test.go"
# Escape 6: a three-deep chain, declared caller-first so one fixpoint pass
# cannot reach the proof.
printf 'package calm\n\nimport "testing"\n\nfunc TestCalmChainProof(t *testing.T) {\n\tcalmChainA(t)\n}\n' >"${calm}/calm_chain_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc calmChainA(t *testing.T) { calmChainB(t) }\n\nfunc calmChainB(t *testing.T) { _ = calmChainC() }\n\nfunc calmChainC() string { return os.Getenv("ESHU_CALM_CHAIN_PROOF_DSN") }\n' >"${calm}/calm_chain_test.go"
# Escape 7: a DSN env name built by string concatenation -- two literals, a
# parenthesized chain split mid-token across lines, and a literal joined to a
# const whose own value names DSN. A chain that never spells DSN stays out.
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmConcatEnv = "ESHU_CALM_CONCAT_PROOF_" + "DSN"\n\nfunc TestCalmConcatProof(t *testing.T) {\n\t_ = os.Getenv(calmConcatEnv)\n}\n' >"${calm}/calm_concat_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmSplitEnv = ("ESHU_CALM_SPLIT_PROOF_D" +\n\t"SN")\n\nfunc TestCalmSplitProof(t *testing.T) {\n\t_ = os.Getenv(calmSplitEnv)\n}\n' >"${calm}/calm_split_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst (\n\tcalmIdentSuffix = "PROOF_DSN"\n\tcalmIdentEnv    = "ESHU_CALM_IDENT_" + calmIdentSuffix\n)\n\nfunc TestCalmIdentProof(t *testing.T) {\n\t_ = os.Getenv(calmIdentEnv)\n}\n' >"${calm}/calm_ident_proof_test.go"
printf 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmURLEnv = "ESHU_CALM_URL_" + "PROOF_URL"\n\nfunc TestCalmConcatURLProof(t *testing.T) {\n\t_ = os.Getenv(calmURLEnv)\n}\n' >"${calm}/calm_concat_url_proof_test.go"
# Escape 8: the helper sits in its own file and holds a raw-string Go fixture
# whose column-0 func line precedes the real DSN read; the span must not end there.
printf 'package calm\n\nimport "testing"\n\nfunc TestCalmDecoyProof(t *testing.T) {\n\t_ = calmDecoyOpen()\n}\n' >"${calm}/calm_decoy_proof_test.go"
printf 'package calm\n\nimport "os"\n\nfunc calmDecoyOpen() string {\n\tconst fixture = `\nfunc calmDecoyFixture() {}\n`\n\t_ = fixture\n\treturn os.Getenv("ESHU_CALM_DECOY_PROOF_DSN")\n}\n' >"${calm}/calm_decoy_helper.go"
if command -v gofmt >/dev/null 2>&1; then
	[[ -z "$(gofmt -l "${calm}")" ]] || fail "proof fixtures are not gofmt-clean: $(gofmt -l "${calm}" | tr '\n' ' ')"
fi
calm_gated="calm_chain_proof_test.go calm_concat_proof_test.go calm_const_proof_test.go calm_decoy_proof_test.go calm_helper_proof_test.go calm_ident_proof_test.go calm_multiline_proof_test.go calm_nested_proof_test.go calm_nontest_proof_test.go calm_quiet_skip_proof_test.go calm_skip_proof_test.go calm_split_proof_test.go calm_value_proof_test.go calm_xconst_proof_test.go calm_xpkg_proof_test.go"
calm_found="$(python3 - "${repo_root}" "${calm_rel}" <<'EOF'
import subprocess
import sys

root, rel = sys.argv[1:]
sys.path.insert(0, f"{root}/scripts/lib")
from live_tests_proof_dsn import dsn_gated_proofs

tracked = subprocess.run(["git", "-C", root, "ls-files", "--others", "--exclude-standard", "--cached"],
                         capture_output=True, text=True, check=True).stdout.split()
print(" ".join(p.rsplit("/", 1)[1] for p in dsn_gated_proofs(root, tracked) if p.startswith(rel + "/")))
EOF
)"
[[ "${calm_found}" == "${calm_gated}" ]] || fail "DSN-gated fixture set mismatch: got '${calm_found}' want '${calm_gated}'"
cp "${calm}/promoted.yaml" "${calm}/proof-unclassified.yaml"
proof_err="$(REPO_ROOT="${repo_root}" LEDGER_PATH="${calm}/proof-unclassified.yaml" "${script}" 2>&1)" &&
	fail "validator passed with unclassified DSN-skipping proof files"
[[ "${proof_err}" == *"20 unclassified proof test(s)"* ]] ||
	fail "unexpected unclassified proof error: ${proof_err}"
calm_plain="calm_comment_proof_test.go calm_concat_url_proof_test.go calm_hermetic_proof_test.go calm_setup_proof_test.go calm_xpkg_label_proof_test.go"
awk -v rel="${calm_rel}" -v names="${calm_plain}" '{ print } $0 == "non_dsn_proofs:" {
	n = split(names, list, " "); for (i = 1; i <= n; i++) printf "  - file: %s/%s\n    reason: fixture hermetic proof\n", rel, list[i] }' \
	"${calm}/promoted.yaml" >"${calm}/proof-classified.yaml"
for proof in ${calm_gated}; do
	printf '  - file: %s/%s\n    tag: ~\n    class: scheduled\n    reason: fixture DSN-gated proof with no CI runner\n' "${calm_rel}" "${proof}" >>"${calm}/proof-classified.yaml"
done
pin_fixture_legacy "${calm}/proof-classified.yaml"
REPO_ROOT="${repo_root}" LEDGER_PATH="${calm}/proof-classified.yaml" "${script}" >/dev/null 2>&1 ||
	fail "validator rejected classified DSN-gated proof rows beside declared hermetic proof files"

printf 'test-verify-live-tests-ledger: RED/GREEN pair passed\n'
