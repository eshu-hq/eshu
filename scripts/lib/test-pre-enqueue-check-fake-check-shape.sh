#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Fake check-shape.sh for scripts/dev/test-pre-enqueue-check.sh (#12129). The
# real script comes from the eshu-agent-kit and is not installed in the CI job
# that runs the self-test, so the self-test points PRE_ENQUEUE_CHECK_SHAPE at
# this stand-in. It speaks the real contract: `--pr <file>`, a `FAIL <rule>:
# <message>` line and exit 1 when the draft is bad, exit 0 otherwise. A body
# line that starts with SHAPE-FAIL makes it fail; SHAPE-QUIET-FAIL exits 1 with
# no FAIL line; SHAPE-USAGE exits 2. Every call's argv is appended to
# $FIXTURES/shape-calls.log.
set -euo pipefail
printf '%s\n' "$*" >>"${FIXTURES}/shape-calls.log"
[[ "${1:-}" == --pr && -f "${2:-}" ]] || {
	echo "fake check-shape: want --pr <file>" >&2
	exit 2
}
if rg -q '^SHAPE-USAGE' "$2"; then exit 2; fi
if rg -q '^SHAPE-QUIET-FAIL' "$2"; then exit 1; fi
if rg -q '^SHAPE-FAIL' "$2"; then
	echo "FAIL lead: no lead: the first paragraph after the Refs line must be bold from start to end"
	exit 1
fi
echo "OK shape check passed (pr)"
