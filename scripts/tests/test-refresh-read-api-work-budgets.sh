#!/usr/bin/env bash
# test-refresh-read-api-work-budgets.sh - test mirror for
# scripts/generate/refresh-read-api-work-budgets.sh. Runs without Docker, Postgres, or a
# Go build: asserts the formulas on a fixture, byte-idempotency, input-order
# independence, and the failure paths (malformed report, no reports, nothing to
# derive the default row from).
set -euo pipefail
export LC_ALL=C

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="${repo_root}/scripts/generate/refresh-read-api-work-budgets.sh"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

fail() {
	printf 'test-refresh-read-api-work-budgets: FAIL: %s\n' "$*" >&2
	exit 1
}

printf 'default\t1500\n\nGET /a\t1000\tnamed a\nGET /b\t1000\tnamed b\nGET /z\t1000\tnamed zero-base\n' >"${work}/named.txt"

cat >"${work}/r1.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":10,"blks":1000,"rows":4}},
 {"route":"GET /b","p95_ms":1,"work":{"calls":26,"blks":63019,"rows":25}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}},
 {"route":"GET /z","p95_ms":1,"work":{"calls":1,"blks":1,"rows":0}}
]}
JSON
cat >"${work}/r2.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":12,"blks":900,"rows":5}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":3,"blks":700,"rows":1}},
 {"route":"GET /d","p95_ms":1,"work":{"calls":1,"blks":1,"rows":0}}
]}
JSON

run() { bash "${script}" --named-from "${work}/named.txt" --baseline /dev/null "$@"; }
# --baseline /dev/null: these cases assert the FORMULAS, so they must not also
# depend on whatever the committed table happens to hold. The ratchet gets its
# own cases below.
run_ratcheted() { bash "${script}" --named-from "${work}/named.txt" "$@"; }

out1="$(run "${work}/r1.json" "${work}/r2.json")" || fail "renders a valid fixture"

# calls = ceil(max*1.25)+5, blks = ceil(max*3), rows = ceil(max*2) over the max
# across reports; the default row uses the max over the unnamed routes (c, d).
expect() {
	printf '%s\n' "${out1}" | rg -qxF -- "$1" || fail "missing line: $1"
}
expect "default	9	2100	2"
expect "GET /a	20	3000	10	GREEN-derived work guard"
expect "GET /b	38	189057	50	GREEN-derived work guard"
# A named route whose own work is at the noise floor (1 call, 1 block, 0 rows)
# would render 7/3/0, so one stray statement or row in the meter window would
# breach it. Named rows are floored at the default row's values (9/2100/2 here).
expect "GET /z	9	2100	2	GREEN-derived work guard"

printf '%s\n' "${out1}" | rg -q '^GET /c' && fail "unnamed route GET /c must not get its own row"

# Idempotent, and independent of report order.
out2="$(run "${work}/r1.json" "${work}/r2.json")"
cmp -s <(printf '%s\n' "${out1}") <(printf '%s\n' "${out2}") || fail "second run differs from the first"
out3="$(run "${work}/r2.json" "${work}/r1.json")"
cmp -s <(printf '%s\n' "${out1}") <(printf '%s\n' "${out3}") || fail "output depends on report order"

# --out writes the same bytes as stdout.
run --out "${work}/table.txt" "${work}/r1.json" "${work}/r2.json"
# Only line 1 may differ: the header names the file the table was rendered for.
cmp -s <(printf '%s\n' "${out1}" | tail -n +2) <(tail -n +2 "${work}/table.txt") || fail "--out differs from stdout past the header line"

# Negative cases.
expect_exit() {
	local want="$1"
	shift
	local got=0
	"$@" >/dev/null 2>&1 || got=$?
	[[ "${got}" -eq "${want}" ]] || fail "exit ${got}, want ${want}: $*"
}
printf '{"routes":[{"route":"GET /a","work":{"calls":"x"}}]}' >"${work}/bad.json"
expect_exit 2 bash "${script}" --named-from "${work}/named.txt" "${work}/bad.json"
printf 'not json' >"${work}/garbage.json"
expect_exit 2 bash "${script}" --named-from "${work}/named.txt" "${work}/garbage.json"
expect_exit 2 bash "${script}" --named-from "${work}/named.txt"
expect_exit 2 bash "${script}" --named-from "${work}/named.txt" "${work}/missing.json"
printf '{"routes":[{"route":"GET /a","work":{"calls":1,"blks":1,"rows":1}}]}' >"${work}/only-named.json"
expect_exit 3 bash "${script}" --named-from "${work}/named.txt" "${work}/only-named.json"


# --- ratchet ---------------------------------------------------------------
# The guard that #6843 did not have: it raised these two rows from 74739 to
# 663066 blks in the same PR that caused the 8.9x work increase, and nothing
# objected, so the work gate stayed green while the route went 145ms -> 2.1s.

printf 'default\t9\t2100\t2\n\nGET /a\t20\t3000\t10\tGREEN-derived work guard\nGET /b\t38\t189057\t50\tGREEN-derived work guard\nGET /z\t9\t2100\t2\tGREEN-derived work guard\n' >"${work}/baseline.txt"

# GREEN: rendering the same reports against their own committed output passes.
run_ratcheted --baseline "${work}/baseline.txt" "${work}/r1.json" "${work}/r2.json" >/dev/null \
	|| fail "ratchet must allow an unchanged render"

# GREEN: growth at or under the threshold passes. /a is 3000 blks committed;
# 1000 -> 1400 raw renders 4200, exactly 1.4x, under 1.5x.
cat >"${work}/under.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":10,"blks":1400,"rows":4}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
run_ratcheted --baseline "${work}/baseline.txt" "${work}/under.json" >/dev/null \
	|| fail "ratchet must allow growth at or under the threshold"

# RED: the #6843 shape. /a's work jumps 8.9x, exactly as reducer_cloud_resource_identity
# and terraform_state_resource did, and the render must be refused.
cat >"${work}/regressed.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":10,"blks":8900,"rows":4}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
set +e
red_out="$(run_ratcheted --baseline "${work}/baseline.txt" "${work}/regressed.json" 2>&1 >/dev/null)"
red_rc=$?
set -e
[[ "${red_rc}" -eq 3 ]] || fail "seeded 8.9x regression must exit 3, got ${red_rc}"
printf '%s' "${red_out}" | rg -q 'RATCHET' || fail "refusal must name the ratchet"
printf '%s' "${red_out}" | rg -q 'GET /a: 3000 -> 26700 blks' || fail "refusal must show the route, old and new blks: ${red_out}"
printf '%s' "${red_out}" | rg -q 'accept-regression' || fail "refusal must name the escape hatch"

# GREEN: the same regression is allowed once the caller names it and an issue.
run_ratcheted --baseline "${work}/baseline.txt" \
	--accept-regression 'GET /a=#6843 graph-only labels now serve from fact truth' \
	"${work}/regressed.json" >/dev/null \
	|| fail "--accept-regression must allow the named route"

# The escape hatch must not be usable without saying why.
set +e
bash "${script}" --named-from "${work}/named.txt" --baseline "${work}/baseline.txt" \
	--accept-regression 'GET /a=' "${work}/regressed.json" >/dev/null 2>&1
empty_rc=$?
set -e
[[ "${empty_rc}" -ne 0 ]] || fail "--accept-regression must reject an empty reason"

# Accepting one route must not silently accept another.
cat >"${work}/two_regressed.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":10,"blks":8900,"rows":4}},
 {"route":"GET /b","p95_ms":1,"work":{"calls":26,"blks":630190,"rows":25}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
set +e
two_out="$(run_ratcheted --baseline "${work}/baseline.txt" \
	--accept-regression 'GET /a=#6843' "${work}/two_regressed.json" 2>&1 >/dev/null)"
two_rc=$?
set -e
[[ "${two_rc}" -eq 3 ]] || fail "an unaccepted second regression must still exit 3, got ${two_rc}"
printf '%s' "${two_out}" | rg -q 'GET /b' || fail "refusal must name the unaccepted route"
printf '%s' "${two_out}" | rg -q 'ACCEPTED GET /a' || fail "accepted route must be reported, not hidden"

# The threshold must admit the fix for the very regression it blocks. #6843's
# work must be refused (8.9x, above), but #6912's post-fix value must pass:
# entities scan ~24,893 + fact table ~2,112 + readiness ~= 27,005 raw blks
# renders 81,015, which is 1.08x the pre-#6843 committed 74,739. A ratchet that
# blocks its own fix is worse than no ratchet.
printf 'default\t9\t2100\t2\n\nGET /a\t13\t74739\t80\tGREEN-derived work guard\n' >"${work}/pre_regression.txt"
cat >"${work}/postfix.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":150,"work":{"calls":4,"blks":27005,"rows":44}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
postfix_out="$(run_ratcheted --baseline "${work}/pre_regression.txt" "${work}/postfix.json")" \
	|| fail "the ratchet must admit the legitimate post-fix budget (1.08x)"
printf '%s\n' "${postfix_out}" | rg -qxF -- "GET /a	10	81015	88	GREEN-derived work guard" \
	|| fail "post-fix row should render 81015"

# --- collapse direction ------------------------------------------------------
# A budget that COLLAPSES disarms a guard silently: nothing fails when it lands,
# and the next PR to touch the route breaches for no visible reason. Found on
# #6912: reverting #6843 deleted the seed that /cloud/inventory reads, dropping
# it 145851 -> 21 blks (6945x) in a PR about two unrelated routes.
# Mirrors the script's ratchet_drop_factor; the test asserts the ratio, not a number.
ratchet_drop_factor_test=20
printf 'default\t9\t2100\t2\n\nGET /a\t13\t145851\t16\tGREEN-derived work guard\n' >"${work}/collapse_base.txt"
cat >"${work}/collapsed.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":4,"blks":7,"rows":16}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
set +e
drop_out="$(run_ratcheted --baseline "${work}/collapse_base.txt" "${work}/collapsed.json" 2>&1 >/dev/null)"
drop_rc=$?
set -e
[[ "${drop_rc}" -eq 3 ]] || fail "a 6945x collapse must exit 3, got ${drop_rc}"
printf '%s' "${drop_out}" | rg -q 'COLLAPSED' || fail "refusal must name the collapse"
# Assert the ratio crosses the threshold, not the rendered number. The rendered
# value is fixture-dependent: named rows are floored at the default row, and the
# default tracks the max over UNNAMED routes. This fixture's unnamed GET /c reads
# 500 blks, so the floor is 1500 and the collapse renders 145851 -> 1500 (97x).
# The real #6912 case had a default row of 18, so ceil(7*3)=21 cleared the floor
# and rendered 145851 -> 21 (6945x). Both fire; only the ratio is invariant.
drop_new="$(printf '%s' "${drop_out}" | rg -o 'GET /a: 145851 -> [0-9]+ blks' | rg -o '> [0-9]+' | rg -o '[0-9]+')"
[[ -n "${drop_new}" ]] || fail "refusal must show the route and both values: ${drop_out}"
(( ratchet_drop_factor_test * drop_new < 145851 )) \
	|| fail "rendered ${drop_new} must be past the ${ratchet_drop_factor_test}x collapse threshold below 145851"
printf '%s' "${drop_out}" | rg -q 'corpus shrank' || fail "refusal must point at the corpus, which is the usual cause"

# A real optimisation must still pass. #6912's read-model fix drops these routes
# 663066 -> 81015, which is 8.2x and well inside the 20x factor.
printf 'default\t9\t2100\t2\n\nGET /a\t13\t663066\t88\tGREEN-derived work guard\n' >"${work}/opt_base.txt"
cat >"${work}/optimised.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":150,"work":{"calls":4,"blks":27005,"rows":44}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
run_ratcheted --baseline "${work}/opt_base.txt" "${work}/optimised.json" >/dev/null \
	|| fail "a genuine 8.2x optimisation must pass the collapse guard"

# The collapse is allowed once the caller names it and an issue.
run_ratcheted --baseline "${work}/collapse_base.txt" \
	--accept-drop 'GET /a=#6912 seed intentionally removed' "${work}/collapsed.json" >/dev/null \
	|| fail "--accept-drop must allow the named route"

# --accept-regression must NOT silence a collapse: they are different failures.
set +e
run_ratcheted --baseline "${work}/collapse_base.txt" \
	--accept-regression 'GET /a=#6912' "${work}/collapsed.json" >/dev/null 2>&1
wrong_flag_rc=$?
set -e
[[ "${wrong_flag_rc}" -eq 3 ]] || fail "--accept-regression must not silence a collapse"

# ...and the mirror case. --accept-drop must not silence a growth regression
# either. Each flag is one-directional on purpose: a caller who has justified a
# collapse has said nothing about growth, so neither flag may wave the other
# direction through.
set +e
run_ratcheted --baseline "${work}/baseline.txt" \
	--accept-drop 'GET /a=#6912' "${work}/regressed.json" >/dev/null 2>&1
wrong_drop_rc=$?
set -e
[[ "${wrong_drop_rc}" -eq 3 ]] || fail "--accept-drop must not silence a growth regression"

# A typo'd --baseline must fail closed, not silently skip the ratchet.
set +e
bash "${script}" --named-from "${work}/named.txt" --baseline "${work}/no_such_file.txt" \
	"${work}/r1.json" >/dev/null 2>&1
typo_rc=$?
set -e
[[ "${typo_rc}" -ne 0 ]] || fail "an explicitly named missing baseline must not silently disable the ratchet"
# but /dev/null stays the documented way to render a first-ever table
run_ratcheted --baseline /dev/null "${work}/r1.json" >/dev/null \
	|| fail "--baseline /dev/null must remain a legitimate no-baseline render"

# Default-baseline resolution: with no --baseline, an existing --out file IS
# the baseline (the path CI takes). A regressed render must exit 3 and leave
# the file byte-identical -- the write happens only after the ratchet passes.
cp "${work}/baseline.txt" "${work}/live-out.txt"
set +e
bash "${script}" --named-from "${work}/named.txt" --out "${work}/live-out.txt" \
	"${work}/regressed.json" >/dev/null 2>&1
live_rc=$?
set -e
[[ "${live_rc}" -eq 3 ]] || fail "default-baseline regressed render exit ${live_rc}, want 3"
cmp -s "${work}/live-out.txt" "${work}/baseline.txt" \
	|| fail "a refused render must not touch the default-baseline --out file"

# The default row is ratcheted too: it is the fallback budget for every unnamed
# route, so inflating it disarms all of them at once.
printf 'default\t9\t100\t2\n\nGET /a\t20\t3000\t10\tGREEN-derived work guard\n' >"${work}/tight_default.txt"
set +e
def_out="$(run_ratcheted --baseline "${work}/tight_default.txt" "${work}/r1.json" "${work}/r2.json" 2>&1 >/dev/null)"
def_rc=$?
set -e
[[ "${def_rc}" -eq 3 ]] || fail "an inflated default row must trip the ratchet, got ${def_rc}"
printf '%s' "${def_out}" | rg -q '^  default: 100 -> ' || fail "refusal must name the default row: ${def_out}"

# calls and rows are ratcheted on the same thresholds as blks: an N+1 shows up in
# calls and a result explosion in rows, and guarding only blks would leave the
# same hole in two other columns.
printf 'default\t9\t2100\t2\n\nGET /a\t200\t3000\t400\tGREEN-derived work guard\n' >"${work}/counters_base.txt"
cat >"${work}/n_plus_one.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":800,"blks":1000,"rows":200}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
set +e
calls_out="$(run_ratcheted --baseline "${work}/counters_base.txt" "${work}/n_plus_one.json" 2>&1 >/dev/null)"
calls_rc=$?
set -e
[[ "${calls_rc}" -eq 3 ]] || fail "an N+1 (calls 200 -> 1005) must trip the ratchet, got ${calls_rc}"
printf '%s' "${calls_out}" | rg -q 'GET /a: 200 -> [0-9]+ calls' || fail "refusal must name the calls counter: ${calls_out}"

# Below the noise floor a ratio is meaningless: the default row's rows can go
# 2 -> 0 legitimately, and that must not read as a 100% collapse.
run_ratcheted --baseline "${work}/baseline.txt" "${work}/r1.json" "${work}/r2.json" >/dev/null \
	|| fail "small-value counters must not trip the ratchet as noise"

# A route absent from the baseline is new and has nothing to ratchet against.
printf 'default\t9\t2100\t2\n' >"${work}/empty_baseline.txt"
run_ratcheted --baseline "${work}/empty_baseline.txt" "${work}/r1.json" "${work}/r2.json" >/dev/null \
	|| fail "a route with no committed row must not trip the ratchet"

# The ratchet must not change the rendered bytes.
ratchet_out="$(run_ratcheted --baseline "${work}/baseline.txt" "${work}/r1.json" "${work}/r2.json")"
[[ "${ratchet_out}" == "${out1}" ]] || fail "the ratchet must gate output, never alter it"

# --- provenance (#11170) -----------------------------------------------------
# A row accepted past the ratchet must say so in its own reason column, naming
# the issue, so a reader of the committed table never mistakes it for a plain
# GREEN-derived row. Rows that needed no flag keep the plain reason.
acc_out="$(run_ratcheted --baseline "${work}/baseline.txt" \
	--accept-regression 'GET /a=#6843 graph-only labels now serve from fact truth' \
	"${work}/regressed.json" 2>/dev/null)" || fail "accepted regression must still render"
printf '%s\n' "${acc_out}" | rg -qF "GET /a	" || fail "accepted render lost GET /a"
a_line="$(printf '%s\n' "${acc_out}" | rg '^GET /a	')"
[[ "${a_line##*	}" == "GREEN-derived work guard; accepted past the ratchet: #6843 graph-only labels now serve from fact truth" ]] \
	|| fail "an accepted row must carry the accepting issue in its reason column, got: ${a_line}"
plain_line="$(run_ratcheted --baseline "${work}/baseline.txt" "${work}/r1.json" "${work}/r2.json" | rg '^GET /b	')"
[[ "${plain_line##*	}" == "GREEN-derived work guard" ]] || fail "a row that needed no flag keeps the plain reason, got: ${plain_line}"

# The header restates provenance: each input report's sha256 (sorted, so report
# order never changes the bytes), the accept flags used, and any --note lines.
sha_of() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'; else shasum -a 256 "$1" | awk '{print $1}'; fi; }
prov_out="$(run_ratcheted --baseline "${work}/baseline.txt" \
	--accept-regression 'GET /a=#6843 graph-only labels now serve from fact truth' \
	--note 'leg=legacy' --note 'commit=0123abc' "${work}/regressed.json" 2>/dev/null)"
printf '%s\n' "${prov_out}" | rg -qxF "# report sha256: $(sha_of "${work}/regressed.json")" || fail "header must carry the report sha256"
printf '%s\n' "${prov_out}" | rg -qxF "# accepted past the ratchet: GET /a=#6843 graph-only labels now serve from fact truth" || fail "header must carry the accept flag"
printf '%s\n' "${prov_out}" | rg -qxF "# note: leg=legacy" || fail "header must carry --note lines"
printf '%s\n' "${prov_out}" | rg -qxF "# note: commit=0123abc" || fail "header must carry every --note line"
prov_swap="$(run_ratcheted --baseline "${work}/baseline.txt" "${work}/r2.json" "${work}/r1.json")"
prov_ord="$(run_ratcheted --baseline "${work}/baseline.txt" "${work}/r1.json" "${work}/r2.json")"
[[ "${prov_swap}" == "${prov_ord}" ]] || fail "provenance header must not depend on report order"

# An accept flag the ratchet never needed must not print as "accepted past the
# ratchet": the header says what was accepted, not what was passed on the command
# line. /a does not move here, so the flag is unused.
unused_out="$(run_ratcheted --baseline "${work}/baseline.txt" \
	--accept-regression 'GET /a=#6843 this flag is never needed' "${work}/r1.json" "${work}/r2.json" 2>/dev/null)"
if printf '%s\n' "${unused_out}" | rg -q 'accepted past the ratchet'; then
	fail "an accept flag the ratchet did not need must not appear in the header or a reason column"
fi

# The table header names the file it was rendered for, so a second table (the
# winners leg's) does not claim to be read-api-route-work-budgets.txt.
run_ratcheted --baseline /dev/null --out "${work}/read-api-route-work-budgets-winners.txt" "${work}/r1.json" "${work}/r2.json" >/dev/null 2>&1
head -1 "${work}/read-api-route-work-budgets-winners.txt" | rg -q '^# read-api-route-work-budgets-winners\.txt -- GENERATED' \
	|| fail "the header must name the rendered file, got: $(head -1 "${work}/read-api-route-work-budgets-winners.txt")"
run_ratcheted --baseline /dev/null "${work}/r1.json" "${work}/r2.json" | head -1 | rg -q '^# read-api-route-work-budgets\.txt -- GENERATED' \
	|| fail "a stdout render keeps the default table name in the header"

# --- two-table render recipe (review of #11170) ------------------------------
# Each leg's table is ratcheted against its OWN committed copy. The winners rows
# are far smaller than the legacy rows by design, so baselining the winners table
# against the legacy table trips the collapse ratchet (exit 3) and invites a
# false --accept-drop.
printf 'default\t9\t2100\t2\n\nGET /a\t20\t307638\t18\tGREEN-derived work guard\n' >"${work}/leg-legacy.txt"
printf 'default\t9\t2100\t2\n\nGET /a\t20\t2403\t18\tGREEN-derived work guard\n' >"${work}/leg-winners.txt"
cat >"${work}/winners-report.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":10,"blks":801,"rows":4}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
set +e
run_ratcheted --baseline "${work}/leg-legacy.txt" --out "${work}/w1.txt" "${work}/winners-report.json" >/dev/null 2>&1
wrong_rc=$?
run_ratcheted --baseline "${work}/leg-winners.txt" --out "${work}/w2.txt" "${work}/winners-report.json" >/dev/null 2>&1
right_rc=$?
set -e
[[ "${wrong_rc}" -eq 3 ]] || fail "baselining the winners render on the legacy table must trip the collapse ratchet (exit 3), got ${wrong_rc}"
[[ "${right_rc}" -eq 0 ]] || fail "baselining the winners render on its own committed table must pass, got ${right_rc}"

# The documented recipe must use each table's own baseline: the winners render in
# docs/internal/testing/read-api-latency-gate-budgets.md never
# pairs the legacy baseline file with the winners output file.
recipe_doc="${repo_root}/docs/internal/testing/read-api-latency-gate-budgets.md"
rg -q -- '--baseline /tmp/baseline-winners\.txt' "${recipe_doc}" || fail "the recipe must baseline the winners render on the committed winners table"
if rg -U -q -- '--baseline /tmp/baseline-legacy\.txt \\\n  --out [^\n]*-winners\.txt' "${recipe_doc}"; then
	fail "the recipe pairs the legacy baseline with the winners table"
fi

# --- --hold-blks (#10880) ----------------------------------------------------
# A route whose measured blks are steady but whose 3x formula overshoots the
# committed row keeps the committed blks, so a later doubling still breaches.
# Fixture mirrors the winners impact rows: 2403 committed, 1605 measured, so the
# formula renders 4815 and the plain render trips the 1.5x growth ratchet.
cat >"${work}/hold.json" <<'JSON'
{"routes":[
 {"route":"GET /a","p95_ms":1,"work":{"calls":10,"blks":1605,"rows":4}},
 {"route":"GET /c","p95_ms":1,"work":{"calls":2,"blks":500,"rows":0}}
]}
JSON
hold() { run_ratcheted --baseline "${work}/leg-winners.txt" "$@"; }
expect_exit 3 hold "${work}/hold.json"
held_out="$(hold --hold-blks 'GET /a=#10880 route V' "${work}/hold.json" 2>/dev/null)" \
	|| fail "--hold-blks must render a held row"
printf '%s\n' "${held_out}" | rg -qxF -- "GET /a	18	2403	8	GREEN-derived work guard; held at the committed blks: #10880 route V" \
	|| fail "held row must keep committed blks, formula calls/rows, and say why: ${held_out}"
printf '%s\n' "${held_out}" | rg -qxF -- "# held at the committed blks: GET /a=#10880 route V (committed 2403, formula 4815, measured max 1605)" \
	|| fail "header must record the hold with committed, formula and measured blks"
# Byte-identical on rerun through --out.
hold --hold-blks 'GET /a=#10880 route V' --out "${work}/held.txt" "${work}/hold.json" >/dev/null 2>&1
cp "${work}/held.txt" "${work}/held1.txt"
hold --hold-blks 'GET /a=#10880 route V' --out "${work}/held.txt" "${work}/hold.json" >/dev/null 2>&1
cmp -s "${work}/held.txt" "${work}/held1.txt" || fail "a held render must be byte-identical on rerun"
# RED: measured blks above the committed row cannot be held; that is a regression.
printf '{"routes":[{"route":"GET /a","work":{"calls":10,"blks":2500,"rows":4}},{"route":"GET /c","work":{"calls":2,"blks":500,"rows":0}}]}' >"${work}/hold-over.json"
expect_exit 3 hold --hold-blks 'GET /a=#10880' "${work}/hold-over.json"
# Fractional measured means are the normal case: 1604.6 holds, 2403.4 is a regression.
printf '{"routes":[{"route":"GET /a","work":{"calls":10,"blks":1604.6,"rows":4}},{"route":"GET /c","work":{"calls":2,"blks":500,"rows":0}}]}' >"${work}/hold-frac.json"
frac_out="$(hold --hold-blks 'GET /a=#10880' "${work}/hold-frac.json" 2>/dev/null)" \
	|| fail "--hold-blks must hold a fractional measured mean below the committed blks"
printf '%s\n' "${frac_out}" | rg -q -- 'measured max 1604\.6' || fail "header must record the fractional measured max: ${frac_out}"
printf '{"routes":[{"route":"GET /a","work":{"calls":10,"blks":2403.4,"rows":4}},{"route":"GET /c","work":{"calls":2,"blks":500,"rows":0}}]}' >"${work}/hold-frac-over.json"
expect_exit 3 hold --hold-blks 'GET /a=#10880' "${work}/hold-frac-over.json"
# RED: a committed row below the rendered default blks cannot be held (the floor).
printf 'default\t8\t1500\t2\n\nGET /a\t18\t1000\t8\tGREEN-derived work guard\n' >"${work}/hold-low.txt"
printf '{"routes":[{"route":"GET /a","work":{"calls":10,"blks":400,"rows":4}},{"route":"GET /c","work":{"calls":2,"blks":500,"rows":0}}]}' >"${work}/hold-floor.json"
expect_exit 3 run_ratcheted --baseline "${work}/hold-low.txt" --hold-blks 'GET /a=#10880' "${work}/hold-floor.json"
# RED: a route absent from the baseline or from the reports exits 2.
expect_exit 2 hold --hold-blks 'GET /nope=#10880' "${work}/hold.json"
expect_exit 2 run_ratcheted --baseline "${work}/baseline.txt" --hold-blks 'GET /b=#10880' "${work}/hold.json"
expect_exit 2 hold --hold-blks 'GET /a=no issue' "${work}/hold.json"
# GREEN: an unused hold (formula <= committed) records nothing.
unused_hold="$(run_ratcheted --baseline "${work}/baseline.txt" --hold-blks 'GET /a=#10880' "${work}/r1.json" "${work}/r2.json")" \
	|| fail "an unused --hold-blks must still render"
[[ "${unused_hold}" == "${prov_ord}" ]] || fail "an unused --hold-blks must not change the output"

# Regression (#13632): multiline provenance + note + hold inputs must not pass
# literal newlines via awk -v (rejected by POSIX/BSD awk with "newline in string").
if rg -n -- '-v[[:space:]]+(prov|acc|hld)=' "${repo_root}/scripts/generate/refresh-read-api-work-budgets.sh" >/dev/null; then
	fail "refresh-read-api-work-budgets.sh must pass multiline prov/acc/hld via ENVIRON, not awk -v"
fi
multiline_path="${PATH}"
if command -v gawk >/dev/null 2>&1; then
	mkdir -p "${work}/posix-awk-bin"
	printf '#!/bin/sh\nexec gawk --posix "$@"\n' >"${work}/posix-awk-bin/awk"
	chmod +x "${work}/posix-awk-bin/awk"
	multiline_path="${work}/posix-awk-bin:${PATH}"
fi
multiline_out="$(PATH="${multiline_path}" hold --hold-blks 'GET /a=#10880 route V' --note 'first provenance note' --note 'second provenance note' "${work}/hold.json" 2>"${work}/multiline.err")" \
	|| fail "multiline provenance and hold inputs must succeed under POSIX/BSD awk: $(cat "${work}/multiline.err")"
printf '%s\n' "${multiline_out}" | rg -q -- '^# report sha256: ' || fail "missing report sha256 line in multiline provenance output"
printf '%s\n' "${multiline_out}" | rg -qxF -- '# note: first provenance note' || fail "missing first note in multiline provenance output"
printf '%s\n' "${multiline_out}" | rg -qxF -- '# note: second provenance note' || fail "missing second note in multiline provenance output"
printf '%s\n' "${multiline_out}" | rg -qxF -- "# held at the committed blks: GET /a=#10880 route V (committed 2403, formula 4815, measured max 1605)" \
	|| fail "missing held header line in multiline provenance output"
printf '%s\n' "${multiline_out}" | rg -qxF -- "GET /a	18	2403	8	GREEN-derived work guard; held at the committed blks: #10880 route V" \
	|| fail "missing held row in multiline provenance output"

printf 'test-refresh-read-api-work-budgets: PASS\n'
