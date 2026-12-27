#!/usr/bin/env bash
# Tests that the ESLint flat configuration and shrink-only ratchets enforce
# every acceptance rule (#3763, #12038):
#
#   * no-console + @typescript-eslint/no-unused-vars + import/order
#   * react-hooks/exhaustive-deps (error)
#   * @typescript-eslint/no-floating-promises + no-misused-promises (error)
#   * console-guard/no-raw-page-effects (useEffect, setTimeout,
#     requestAnimationFrame, requestIdleCallback in pages/ and admin/, with
#     per-file shrink-only baseline)
#   * import/no-restricted-paths (console api/components/pages and root src)
#   * scripts/verify-eslint-ratchet.mjs (eslint-disable cap + raw page effect
#     backup AST check + shrink-only baseline enforcement + idempotency)
#   * production eslint.config.js rule-wiring assertions
#
# Exits non-zero on any assertion failure. Designed to run from the repo root
# after `npm ci` locally and in CI.

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${repo_root}"

eslint_bin="${repo_root}/node_modules/.bin/eslint"
if [ ! -x "${eslint_bin}" ]; then
  printf 'test-eslint-config: eslint binary not installed at %s; run npm ci first\n' "${eslint_bin}" >&2
  exit 1
fi

config_path="${repo_root}/tests/lint-fixture/eslint.test.config.mjs"
if [ ! -f "${config_path}" ]; then
  printf 'test-eslint-config: missing test config at %s\n' "${config_path}" >&2
  exit 1
fi

fixture_dir="${repo_root}/tests/lint-fixture"

assert_fail_with_patterns() {
  local fixture_name="$1"
  shift
  local fixture_path="${fixture_dir}/${fixture_name}"
  local out_path
  out_path="$(mktemp)"
  local status

  printf 'test-eslint-config: running eslint on %s (expect FAIL)\n' "${fixture_name}"
  set +e
  "${eslint_bin}" --config "${config_path}" "${fixture_path}" >"${out_path}" 2>&1
  status=$?
  set -e

  if [ "${status}" -eq 0 ]; then
    printf 'test-eslint-config: expected %s to FAIL eslint but it passed\n' "${fixture_name}" >&2
    sed -n '1,200p' "${out_path}" >&2
    rm -f "${out_path}"
    exit 1
  fi
  for pattern in "$@"; do
    if ! grep -Fq "${pattern}" "${out_path}"; then
      printf 'test-eslint-config: expected "%s" in %s report, got:\n' "${pattern}" "${fixture_name}" >&2
      sed -n '1,200p' "${out_path}" >&2
      rm -f "${out_path}"
      exit 1
    fi
  done
  printf 'test-eslint-config: %s correctly failed eslint (exit %d)\n' "${fixture_name}" "${status}"
  rm -f "${out_path}"
}

assert_pass() {
  local fixture_name="$1"
  local fixture_path="${fixture_dir}/${fixture_name}"
  local out_path
  out_path="$(mktemp)"
  local status

  printf 'test-eslint-config: running eslint on %s (expect PASS)\n' "${fixture_name}"
  set +e
  "${eslint_bin}" --config "${config_path}" "${fixture_path}" >"${out_path}" 2>&1
  status=$?
  set -e

  if [ "${status}" -ne 0 ]; then
    printf 'test-eslint-config: expected %s to PASS eslint but it failed with exit %d\n' "${fixture_name}" "${status}" >&2
    sed -n '1,200p' "${out_path}" >&2
    rm -f "${out_path}"
    exit 1
  fi
  printf 'test-eslint-config: %s correctly passed eslint\n' "${fixture_name}"
  rm -f "${out_path}"
}

assert_ratchet_pass() {
  local label="$1"
  shift
  local out_path
  out_path="$(mktemp)"
  local status

  set +e
  node "${repo_root}/scripts/verify-eslint-ratchet.mjs" "$@" >"${out_path}" 2>&1
  status=$?
  set -e
  if [ "${status}" -ne 0 ]; then
    printf 'test-eslint-config: ratchet case "%s" expected PASS, got exit %d:\n' "${label}" "${status}" >&2
    cat "${out_path}" >&2
    rm -f "${out_path}"
    exit 1
  fi
  printf 'test-eslint-config: ratchet "%s" correctly passed\n' "${label}"
  rm -f "${out_path}"
}

assert_ratchet_fail() {
  local label="$1"
  local needle="$2"
  shift 2
  local out_path
  out_path="$(mktemp)"
  local status

  set +e
  node "${repo_root}/scripts/verify-eslint-ratchet.mjs" "$@" >"${out_path}" 2>&1
  status=$?
  set -e
  if [ "${status}" -eq 0 ]; then
    printf 'test-eslint-config: ratchet case "%s" expected FAIL, but it passed:\n' "${label}" >&2
    cat "${out_path}" >&2
    rm -f "${out_path}"
    exit 1
  fi
  if ! grep -Fq "${needle}" "${out_path}"; then
    printf 'test-eslint-config: ratchet case "%s" expected "%s" in output, got:\n' "${label}" "${needle}" >&2
    cat "${out_path}" >&2
    rm -f "${out_path}"
    exit 1
  fi
  printf 'test-eslint-config: ratchet "%s" correctly failed (exit %d)\n' "${label}" "${status}"
  rm -f "${out_path}"
}

# 1. Core rules (#3763): no-console, no-unused-vars, import/order.
assert_fail_with_patterns "bad.ts" "no-console" "no-unused-vars"
assert_pass "clean.ts"
assert_fail_with_patterns "order-bad.ts" "import/order"

# 2. react-hooks/exhaustive-deps upgraded to error (#12038).
assert_fail_with_patterns "exhaustive-deps-bad.tsx" "error" "react-hooks/exhaustive-deps"
assert_pass "exhaustive-deps-clean.tsx"

# 3. Floating and misused promises (#12038).
assert_fail_with_patterns "floating-promise-bad.ts" "@typescript-eslint/no-floating-promises"
assert_fail_with_patterns "misused-promise-bad.ts" "@typescript-eslint/no-misused-promises"
assert_pass "promises-clean.ts"

# 4. Raw useEffect / timer / animation / idle bans in console pages & admin (#12038).
assert_fail_with_patterns \
  "apps/console/src/pages/raw-effects-bad.tsx" \
  "console-guard/no-raw-page-effects" \
  "raw useEffect()" \
  "raw setTimeout()" \
  "raw requestAnimationFrame()" \
  "raw requestIdleCallback()" \
  "apps/console/src/hooks/" \
  "apps/console/src/lib/"
assert_fail_with_patterns \
  "apps/console/src/admin/raw-effects-bad.tsx" \
  "console-guard/no-raw-page-effects" \
  "raw useEffect()" \
  "raw setTimeout()"
assert_pass "apps/console/src/pages/baselined-ok.tsx"
assert_fail_with_patterns \
  "apps/console/src/pages/baselined-exceeded.tsx" \
  "console-guard/no-raw-page-effects" \
  "found 2, baseline allows 1"
assert_pass "apps/console/src/pages/clean-page.tsx"

# 5. Import boundary rules (#12038).
assert_fail_with_patterns "apps/console/src/api/bad-import-components.ts" "import/no-restricted-paths"
assert_fail_with_patterns "apps/console/src/api/bad-import-pages.ts" "import/no-restricted-paths"
assert_fail_with_patterns "apps/console/src/components/bad-import-pages.ts" "import/no-restricted-paths"
assert_fail_with_patterns "apps/console/src/bad-import-marketing.ts" "import/no-restricted-paths"
assert_fail_with_patterns "src/bad-import-console.ts" "import/no-restricted-paths"

# 6. Production eslint.config.js wiring & test-config parity proof.
# shellcheck disable=SC2016
node --input-type=module -e '
import assert from "node:assert/strict";
import prodConfig from "./eslint.config.js";
import testConfig from "./tests/lint-fixture/eslint.test.config.mjs";

const rulesOf = (cfg) => Object.assign({}, ...cfg.filter((c) => c.rules).map((c) => c.rules));
const isError = (v) => v === "error" || (Array.isArray(v) && v[0] === "error");
const prodRules = rulesOf(prodConfig);
const testRules = rulesOf(testConfig);

for (const rule of [
  "react-hooks/exhaustive-deps",
  "@typescript-eslint/no-floating-promises",
  "@typescript-eslint/no-misused-promises",
  "import/no-restricted-paths",
  "console-guard/no-raw-page-effects",
]) {
  assert.ok(isError(prodRules[rule]), `eslint.config.js must enable ${rule} as error`);
  assert.ok(isError(testRules[rule]), `eslint.test.config.mjs must enable ${rule} as error`);
}

const zonesOf = (rules) =>
  (rules["import/no-restricted-paths"]?.[1]?.zones ?? []).map(({ target, from }) => ({
    target,
    from,
  }));
const prodZones = zonesOf(prodRules);
const testZones = zonesOf(testRules);
assert.equal(prodZones.length, 5, "eslint.config.js must define all 5 restricted-path zones");
assert.deepStrictEqual(
  prodZones,
  testZones,
  "eslint.config.js and eslint.test.config.mjs restricted-path zones must match",
);

const guardBlock = (cfg) =>
  cfg.find((c) => c.rules && Object.hasOwn(c.rules, "console-guard/no-raw-page-effects"));
const prodGuard = guardBlock(prodConfig);
const testGuard = guardBlock(testConfig);
assert.ok(prodGuard && testGuard, "both configs must define console-guard/no-raw-page-effects");
assert.deepStrictEqual(
  prodGuard.files,
  ["apps/console/src/pages/**/*.{ts,tsx}", "apps/console/src/admin/**/*.{ts,tsx}"],
  "eslint.config.js console-guard files globs drifted",
);
assert.deepStrictEqual(
  testGuard.files,
  prodGuard.files.map((g) => `**/${g}`),
  "eslint.test.config.mjs console-guard files globs must mirror eslint.config.js",
);
assert.deepStrictEqual(
  prodGuard.ignores,
  testGuard.ignores,
  "eslint.config.js and eslint.test.config.mjs console-guard ignores globs must match",
);
assert.deepStrictEqual(
  prodGuard.ignores,
  ["**/*.test.ts", "**/*.test.tsx"],
  "eslint.config.js console-guard ignores globs drifted",
);
const globalIgnores = prodConfig.find((c) => Array.isArray(c.ignores) && !c.files && !c.rules)?.ignores ?? [];
for (const parserCorpus of [
  "go/internal/replay/parserfixture/testdata/**",
  "go/internal/storage/localgraph/testdata/**",
]) {
  assert.ok(globalIgnores.includes(parserCorpus), `eslint.config.js must ignore parser corpus ${parserCorpus}`);
}
console.log("test-eslint-config: production eslint.config.js rule, zone, and glob parity verified");
'

# 7. Hermetic seeded RED/GREEN tests for scripts/verify-eslint-ratchet.mjs (#12038).
tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

mkdir -p "${tmp_dir}/src" "${tmp_dir}/apps/console/src/pages" "${tmp_dir}/specs"
cat >"${tmp_dir}/apps/console/src/pages/LegacyPage.tsx" <<'EOF'
import { useEffect } from "react";

export function LegacyPage(): string {
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => undefined, []);
  return "legacy";
}
EOF

# Write baseline twice and verify byte-for-byte idempotency.
node "${repo_root}/scripts/verify-eslint-ratchet.mjs" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json" \
  --write-baseline
cp "${tmp_dir}/specs/baseline.json" "${tmp_dir}/specs/baseline.prev.json"
node "${repo_root}/scripts/verify-eslint-ratchet.mjs" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json" \
  --write-baseline
cmp -s "${tmp_dir}/specs/baseline.prev.json" "${tmp_dir}/specs/baseline.json"

assert_ratchet_pass "at-baseline" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json" \
  --check-shrink-against "${tmp_dir}/specs/baseline.prev.json"

# Seeded RED: new file with block /* eslint-disable */ bypasses ESLint itself, caught by ratchet.
cat >"${tmp_dir}/src/Suppressed.ts" <<'EOF'
/* eslint-disable */
export const x = 1;
EOF
assert_ratchet_fail "new-file-block-eslint-disable" "src/Suppressed.ts: found 1 eslint-disable" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json"
rm -f "${tmp_dir}/src/Suppressed.ts"

# Seeded RED: inline rule-config block comment /* eslint no-console: off */ caught by ratchet.
cat >"${tmp_dir}/src/InlineOff.ts" <<'EOF'
/* eslint no-console: off */
export const y = 1;
EOF
assert_ratchet_fail "new-file-inline-eslint-off" "src/InlineOff.ts: found 1 eslint-disable" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json"
rm -f "${tmp_dir}/src/InlineOff.ts"

# Seeded RED: inline /* eslint-env ... */ block directive caught by ratchet.
cat >"${tmp_dir}/src/InlineEnv.ts" <<'EOF'
/* eslint-env node */
export const z = 1;
EOF
assert_ratchet_fail "new-file-inline-eslint-env" "src/InlineEnv.ts: found 1 eslint-disable" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json"
rm -f "${tmp_dir}/src/InlineEnv.ts"

# Seeded GREEN: plain line comment mentioning eslint is not an inline rule directive.
cat >"${tmp_dir}/src/PlainComment.ts" <<'EOF'
// eslint rules live in eslint.config.js
export const ok = 1;
EOF
assert_ratchet_pass "plain-line-comment-not-directive" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json"
rm -f "${tmp_dir}/src/PlainComment.ts"

# Seeded RED: existing baselined file adds a 2nd eslint-disable-next-line.
cat >"${tmp_dir}/apps/console/src/pages/LegacyPage.tsx" <<'EOF'
import { useEffect } from "react";

export function LegacyPage(): string {
  // eslint-disable-next-line react-hooks/exhaustive-deps
  // eslint-disable-next-line no-console
  useEffect(() => undefined, []);
  return "legacy";
}
EOF
assert_ratchet_fail "existing-file-extra-eslint-disable" "found 2 eslint-disable comment(s), baseline allows 1" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json"

# Seeded RED: adding a 2nd raw useEffect() caught by AST backup check too.
cat >"${tmp_dir}/apps/console/src/pages/LegacyPage.tsx" <<'EOF'
import { useEffect } from "react";

export function LegacyPage(): string {
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => undefined, []);
  useEffect(() => undefined, []);
  return "legacy";
}
EOF
assert_ratchet_fail "existing-file-extra-useEffect" "found 2 raw useEffect() call(s), baseline allows 1" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json"

# Seeded RED: re-writing baseline after growth fails --check-shrink-against.
node "${repo_root}/scripts/verify-eslint-ratchet.mjs" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.grown.json" \
  --write-baseline
assert_ratchet_fail "baseline-growth-rejected" "ratchet is shrink-only" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.grown.json" \
  --check-shrink-against "${tmp_dir}/specs/baseline.prev.json"

# Seeded GREEN: shrinking below baseline passes cleanly.
cat >"${tmp_dir}/apps/console/src/pages/LegacyPage.tsx" <<'EOF'
export function LegacyPage(): string {
  return "clean";
}
EOF
assert_ratchet_pass "shrunk-below-baseline" \
  --root "${tmp_dir}" \
  --baseline "${tmp_dir}/specs/baseline.json"

# 8. Hermetic git repo test for scripts/verify-eslint-config.sh shrink-only base wiring (#12038).
git_repo="${tmp_dir}/git-repo"
fake_eslint="${tmp_dir}/fake-eslint"
cat >"${fake_eslint}" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "${fake_eslint}"

git_in() {
  env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR \
    GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 git -C "${git_repo}" "$@"
}

run_verify_in_git_repo() {
  local out_file="$1"
  env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR \
    -u GITHUB_BASE_SHA -u GITHUB_BASE_REF -u GITHUB_EVENT_NAME -u GITHUB_REF -u GITHUB_REF_NAME \
    GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 \
    ESHU_ESLINT_ROOT="${git_repo}" ESHU_ESLINT_BIN="${fake_eslint}" \
    bash "${repo_root}/scripts/verify-eslint-config.sh" >"${out_file}" 2>&1
}

mkdir -p "${git_repo}/apps/console/src/pages" "${git_repo}/specs"
git_in init -q -b main
git_in config user.email "test@example.invalid"
git_in config user.name "Eshu Test"
git_in config core.hooksPath /dev/null
printf '{"private":true}\n' >"${git_repo}/package.json"
git_in add package.json
git_in commit -q -m "initial"
git_in update-ref refs/remotes/origin/main HEAD
git_in switch -q -c intro

cat >"${git_repo}/apps/console/src/pages/LegacyPage.tsx" <<'EOF'
import { useEffect } from "react";
export function LegacyPage(): string {
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => undefined, []);
  return "legacy";
}
EOF
node "${repo_root}/scripts/verify-eslint-ratchet.mjs" \
  --root "${git_repo}" \
  --baseline "${git_repo}/specs/console-eslint-ratchet.v1.json" \
  --write-baseline
git_in add apps/console/src/pages/LegacyPage.tsx specs/console-eslint-ratchet.v1.json
git_in commit -q -m "introduce baseline"

git_out="${tmp_dir}/git-verify.out"
run_verify_in_git_repo "${git_out}"
if ! grep -Fq "not present on base" "${git_out}"; then
  printf 'test-eslint-config: expected missing-base log when baseline is new, got:\n' >&2
  cat "${git_out}" >&2
  exit 1
fi
printf 'test-eslint-config: verify-eslint-config missing-base introduction passed\n'

# Promote baseline onto origin/main, then test matching, growing (RED), and shrinking (GREEN).
git_in update-ref refs/remotes/origin/main HEAD
git_in switch -q -c ratchet-check

run_verify_in_git_repo "${git_out}"
if ! grep -Fq "checking ratchet shrink-only against" "${git_out}"; then
  printf 'test-eslint-config: expected shrink-only check against base, got:\n' >&2
  cat "${git_out}" >&2
  exit 1
fi
printf 'test-eslint-config: verify-eslint-config matching-base passed\n'

cat >"${git_repo}/apps/console/src/pages/LegacyPage.tsx" <<'EOF'
import { useEffect } from "react";
export function LegacyPage(): string {
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => undefined, []);
  useEffect(() => undefined, []);
  return "legacy";
}
EOF
node "${repo_root}/scripts/verify-eslint-ratchet.mjs" \
  --root "${git_repo}" \
  --baseline "${git_repo}/specs/console-eslint-ratchet.v1.json" \
  --write-baseline
git_in add apps/console/src/pages/LegacyPage.tsx specs/console-eslint-ratchet.v1.json
git_in commit -q -m "grow baseline"
if run_verify_in_git_repo "${git_out}"; then
  printf 'test-eslint-config: expected verify-eslint-config to FAIL when baseline grows\n' >&2
  cat "${git_out}" >&2
  exit 1
fi
if ! grep -Fq "ratchet is shrink-only" "${git_out}"; then
  printf 'test-eslint-config: expected shrink-only error on grown baseline, got:\n' >&2
  cat "${git_out}" >&2
  exit 1
fi
printf 'test-eslint-config: verify-eslint-config grown-baseline correctly failed\n'

cat >"${git_repo}/apps/console/src/pages/LegacyPage.tsx" <<'EOF'
export function LegacyPage(): string {
  return "clean";
}
EOF
node "${repo_root}/scripts/verify-eslint-ratchet.mjs" \
  --root "${git_repo}" \
  --baseline "${git_repo}/specs/console-eslint-ratchet.v1.json" \
  --write-baseline
git_in add apps/console/src/pages/LegacyPage.tsx specs/console-eslint-ratchet.v1.json
git_in commit -q -m "shrink baseline"
run_verify_in_git_repo "${git_out}"
printf 'test-eslint-config: verify-eslint-config shrunk-baseline passed\n'

# 9. Real repository ratchet passes cleanly.
assert_ratchet_pass "real-repo"

printf 'test-eslint-config: ok\n'
