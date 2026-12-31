#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused test for scripts/run/demo-corpus-loki-reconcile.sh.
#
# Hermetic: no Docker, no network, no /usr/local/bin/eshu. Static checks pin
# the release contract (component_version and the five granted emitted kinds);
# behavioral checks run the script against a temporary ESHU_COMPONENT_HOME and
# prove it fails closed before ever invoking the eshu CLI.

set -euo pipefail

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
target="$script_dir/../run/demo-corpus-loki-reconcile.sh"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# 1. The reconcile script must be valid sh (it runs as #!/bin/sh in the host
# product image, which carries sh but not bash).
sh -n "$target" || fail "sh -n $target failed"

# 2. The script must pin the release this lane carries and grant every
# eshu-collector-loki v0.2.0 emitted kind. Anchor the kind check to the
# grant loop itself: a kind that survives only in a comment or log line
# must not satisfy the guard.
grep -qF 'component_version="0.2.0"' "$target" \
  || fail "$target does not pin component_version=\"0.2.0\""
grant_loop_count=$(grep -cE '^[[:space:]]*for kind in .*; do[[:space:]]*$' "$target" || true)
[ "$grant_loop_count" -eq 1 ] \
  || fail "expected exactly 1 grant loop line in $target, found $grant_loop_count"
grant_loop_line=$(grep -E '^[[:space:]]*for kind in .*; do[[:space:]]*$' "$target")
grant_kinds_list=${grant_loop_line#*for kind in }
grant_kinds_list=${grant_kinds_list%%;*}
for kind in observability.source_instance observability.observed_log_signal observability.observed_rule observability.active_alert observability.coverage_warning; do
  case " $grant_kinds_list " in
    *" $kind "*) ;;
    *) fail "$target grant loop does not grant emitted kind $kind" ;;
  esac
done
grant_loop_body=$(awk '/^[[:space:]]*for kind in .*; do[[:space:]]*$/{flag=1; next} flag && /^[[:space:]]*done[[:space:]]*$/{flag=0} flag' "$target")
printf '%s\n' "$grant_loop_body" | grep -qF '/usr/local/bin/eshu component grant' \
  || fail "$target grant loop does not invoke /usr/local/bin/eshu component grant"
# shellcheck disable=SC2016
printf '%s\n' "$grant_loop_body" | grep -qF -- '--version "${component_version}"' \
  || fail "$target grant invocation does not pass --version \"\${component_version}\""
# shellcheck disable=SC2016
printf '%s\n' "$grant_loop_body" | grep -qF -- '--kind "${kind}"' \
  || fail "$target grant invocation does not pass --kind \"\${kind}\""

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# 3. A seed carrying a stale manifest version must fail closed with the
# version-mismatch message, before any eshu CLI invocation.
stale_home="$tmp/stale-home"
stale_instance="collector-loki-test"
stale_dir="$stale_home/runtime/$stale_instance"
mkdir -p "$stale_dir"
printf '#!/bin/sh\nexit 0\n' >"$stale_dir/collector"
chmod +x "$stale_dir/collector"
printf 'id: dev.eshu.collector.loki\nversion: 0.1.2\n' >"$stale_dir/manifest.yaml"
stale_out="$tmp/stale.out"
stale_err="$tmp/stale.err"
if ESHU_COMPONENT_HOME="$stale_home" \
  ESHU_COMPONENT_COLLECTOR_INSTANCE_ID="$stale_instance" \
  sh "$target" >"$stale_out" 2>"$stale_err"; then
  fail "reconcile succeeded with stale manifest version 0.1.2, want fail-closed"
fi
grep -qF "does not carry version 0.2.0" "$stale_err" \
  || { cat "$stale_err" >&2; fail "stale-version stderr lacks 'does not carry version 0.2.0'"; }

# 4. A seed without an executable collector binary must fail closed with the
# missing-binary message.
missing_home="$tmp/missing-home"
missing_instance="collector-loki-test"
missing_dir="$missing_home/runtime/$missing_instance"
mkdir -p "$missing_dir"
printf 'id: dev.eshu.collector.loki\nversion: 0.2.0\n' >"$missing_dir/manifest.yaml"
missing_out="$tmp/missing.out"
missing_err="$tmp/missing.err"
if ESHU_COMPONENT_HOME="$missing_home" \
  ESHU_COMPONENT_COLLECTOR_INSTANCE_ID="$missing_instance" \
  sh "$target" >"$missing_out" 2>"$missing_err"; then
  fail "reconcile succeeded with a missing collector binary, want fail-closed"
fi
grep -qF "missing or not executable" "$missing_err" \
  || { cat "$missing_err" >&2; fail "missing-collector stderr lacks 'missing or not executable'"; }

echo "PASS: demo-corpus-loki-reconcile pins 0.2.0, grants all five kinds, and fails closed"
