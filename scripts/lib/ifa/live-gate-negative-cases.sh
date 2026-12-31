#!/usr/bin/env bash
# shellcheck shell=bash disable=SC2034
# Negative controls for the real Ifá live-gate registry matcher. Split out of
# scripts/lib/ifa/live-gate-selector-cases.sh once that file reached 488 of the
# blocking 500-line cap, and sourced back into it so the consuming loops in
# scripts/tests/test-ifa-determinism-registry-lockstep-cases.sh see both arrays
# declared here.
#
# This split is the thing #6200 is about, done deliberately instead of by
# accident. Before this change the four Ifá gates named 71 scripts/lib/ files
# one at a time and carried three globs between them, none reaching this file,
# so a split here would have left
# the new half selecting nothing while the original filename kept its entry --
# nothing dangling, no drift check firing, and the table that proves the live
# gates select correctly half-invisible to them. Both halves are covered by
# `scripts/lib/ifa/live-gate-*.sh` on ifa-determinism and ifa-fault-injection,
# and the file below is a positive control for exactly that.
#
# Every array in the sibling file answers "does this path still select the gate
# it must". None of them can answer the opposite question, and that question got
# sharper the moment per-file trigger lists were replaced by globs: an over-wide
# glob fails no assertion anywhere, it just quietly arms a sharded Docker
# matrix and a three-cell determinism matrix on edits they cannot observe, and
# the bill lands on whoever is waiting for CI.
#
# Each path below is a real file that MUST NOT select either live gate, chosen
# so that a specific plausible over-widening trips it:
#
#   docs/public/architecture.md            a bare '**' or 'docs/**'
#   sdk/go/factschema/{aws,azure}/v1/...   'sdk/go/factschema/**' -- these
#                                          sibling packages are deliberately
#                                          OUT for one reason only: no
#                                          aws_*/azure_* fact kind appears in
#                                          any of the 15 cassette files these
#                                          gates drive, so nothing they run
#                                          decodes one. The two aws_ tokens
#                                          that do appear are payload data --
#                                          Terraform source text and a
#                                          gcp/v1-decoded aws_account_id
#                                          attribute. NOT because the
#                                          binary cannot reach the code --
#                                          24 non-test .go files under
#                                          go/internal/reducer/ import aws/v1
#                                          and 4 import azure/v1, so both
#                                          packages link into eshu-reducer.
#                                          "Which package the file is in, not
#                                          who calls it today" is the rule
#                                          the rest of this change applies,
#                                          and it does not carve these out;
#                                          the fixture does. gcp/v1 is IN for
#                                          the mirror-image reason: the
#                                          gcpcloud cassette both gates
#                                          generate does carry gcp_* facts.
#   go/internal/{contentpolicy,apicontract,telemetry}/...
#                                          'go/**' or 'go/internal/**'
#   go/tools/internal/ifa/{saturation,throughput}/...
#                                          'go/tools/internal/ifa/**' where the
#                                          package root 'go/tools/internal/ifa/*.go'
#                                          is what was meant. Those two are
#                                          sibling PACKAGES that neither
#                                          go/tools/cmd/ifa nor the ifa root package
#                                          imports -- they are the
#                                          ifa-load-saturation gate's
#                                          `go test -race` surface, and
#                                          nothing the live Docker lanes run
#                                          links them.
#
# The four scripts/lib/ entries are the #6200 half. Until this change the two
# live gates had NO glob anywhere under scripts/lib/, so no negative control
# for that directory was possible -- there was nothing to over-widen. There is
# now, and these are the four shapes a hand slips into:
#
#   scripts/lib/common/live-gate-lock.sh          'scripts/lib/*live*' or
#                                          'scripts/lib/*gate*' -- the shared
#                                          host-port mutex every live gate
#                                          takes, so it reads like part of the
#                                          surface and is not: it is generic
#                                          serialisation with no Ifá content.
#                                          Nearest miss to 'ifa_*_live*.sh'.
#   scripts/tests/test-verify-ci-gates-registry-ifa-filter-cases.sh
#                                          'scripts/lib/*ifa*' or
#                                          'scripts/lib/test-*ifa*'. It has
#                                          "ifa" in its name and belongs to the
#                                          registry mirror, not to either live
#                                          gate.
#   scripts/tests/test-precommit-go-filecap-cases.sh
#                                          'scripts/lib/test-*-cases.sh' -- the
#                                          shape 'test-ifa-*-cases.sh' collapses
#                                          to if the family segment is dropped.
#   scripts/lib/golden/corpus-fixtures.sh  'scripts/lib/**' or
#                                          'scripts/lib/*.sh', the widest form
#                                          of the fix this file documents.
#
# The consuming loop also asserts each path still EXISTS. Without that, a
# rename turns a negative control into a check of nothing, which is the same
# false-green shape as the dark triggers this issue is about.
ifa_live_gate_negative_seams=(
	'docs/public/architecture.md'
	'go/internal/content/policy/pattern_generated.go'
	'go/internal/runtime/apicontract/openapispec/spec.go'
	'go/internal/telemetry/instruments.go'
	'go/internal/runtime/apicontract/toolcatalog/catalog.go'
	'go/tools/internal/ifa/saturation/saturation.go'
	'go/tools/internal/ifa/throughput/throughput.go'
	'scripts/lib/common/live-gate-lock.sh'
	'scripts/tests/test-verify-ci-gates-registry-ifa-filter-cases.sh'
	'scripts/tests/test-precommit-go-filecap-cases.sh'
	'scripts/lib/golden/corpus-fixtures.sh'
)

# The array above asks "selects NEITHER live gate", which is the only question
# worth asking about a path no Ifá gate should touch. It cannot ask anything
# about ifa-dead-letter-matrix, the fourth Ifá gate, and every loop in
# scripts/tests/test-ifa-determinism-registry-lockstep-cases.sh names only
# ifa-determinism and ifa-fault-injection -- so a trigger widened on the
# dead-letter gate fails no assertion anywhere in this repository.
#
# That is not hypothetical. An earlier commit on this branch gave
# ifa-dead-letter-matrix 'scripts/lib/ifa/determinism-*.sh' when the only lib
# scripts/verify/ifa-dead-letter-matrix.sh sources is
# ifa_determinism_common.sh, so editing ifa_determinism_lifecycle.sh made
# `make pre-pr` select a live Docker gate that cannot observe the file. The
# trigger is ifa_determinism_common*.sh now; this array is what keeps it there.
#
# Entries are path|required|forbidden. The path is a real file that must keep
# selecting the required gate and must never select the forbidden one, which
# is why it cannot live in the array above -- that array's question is
# "selects nothing", and this file's whole point is that it selects something.
# Naming the required gate is what stops the control from passing because the
# path went dark: "still selects SOMETHING" is not available as a weaker form,
# since no-diff-fragments and no-ai-attribution trigger on "**".
ifa_live_gate_negative_gate_seams=(
	'scripts/lib/ifa/determinism-lifecycle.sh|ifa-determinism|ifa-dead-letter-matrix'
)
