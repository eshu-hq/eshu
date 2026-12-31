# ci-gates-doc-parse.awk - parse specs/ci-gates.v1.yaml and render one
# markdown table row per gate. Read alongside scripts/generate/ci-gates-doc.sh,
# which emits the page header/table header via printf and then invokes this
# script for the table body.
#
# Parsing and rendering are combined in one awk pass deliberately: an earlier
# draft split them (awk parses to a TAB-delimited line, a bash `while read`
# loop renders each row) and hit a real bash 3.2.57 defect — the system bash
# this repo's scripts must run under (see the repo's PATH-order rule) does
# not reliably split `read` fields on a delimiter outside its three built-in
# IFS-whitespace characters (space/tab/newline): a TAB delimiter collapses
# adjacent empty fields (POSIX IFS-whitespace behavior), and a SOH (0x01)
# delimiter does not split at all on this bash, even though the byte is
# genuinely present in the input. Doing both parse and render in awk sidesteps
# the entire class of bug — no shell field-splitting of generated data ever
# happens.
#
# Four record shapes exist in the registry (validated against the live file
# before this parser was written; shape 4 added when a permanently
# local-only gate exposed it as a real, non-synthetic case rather than a
# hypothetical one):
#
#   1. A full local+CI gate: id, name, category, tier, blocking, a
#      local.command, an optional local.test_command, a ci.workflow/ci.job
#      pair, and a triggers list.
#   2. A CI-only gate (5 in the live registry: reducer-contention, e2e-tests,
#      trivy-image, docker-publish, macos-build): no local: block at all —
#      the command cell falls back to ci_only_reason (needs Postgres, Docker
#      Compose, GHCR credentials, a release token, or a macOS runner).
#   3. An alias entry (6 in the live registry, e.g. no-ai-attribution-message,
#      frontend-format-staged): only id and a reason string (a staged- or
#      commit-msg-stage variant of another gate's check, sharing its
#      command). Rendered as its own row shape rather than guessing values
#      that were never in the registry.
#   4. A local-only gate with a real self-test but an intentionally empty
#      local.command -- the shape a permanently local-only guard whose own
#      enforcement cannot run as a command at all takes (e.g. a
#      chicken-and-egg guard whose command would need the very output its run
#      is producing, so running it as its own command inside `make pre-pr`
#      would fail every time). Falling through to shape 2's ci_only_reason
#      fallback would render a bare "—" here, silently hiding that
#      `make pre-pr` genuinely runs the self-test — command_cell surfaces
#      test_command explicitly instead.
#
# Fail-closed: a record whose id is empty, or a file with zero records, is a
# parser or registry bug, not a silent empty table.

BEGIN {
	have_record = 0
	records_seen = 0
	section = ""
}

function reset_record() {
	id = ""; name = ""; category = ""; tier = ""; blocking = ""
	command = ""; test_command = ""; workflow = ""; job = ""; reason = ""; ci_only_reason = ""
	check_names = ""; check_name_count = 0; in_check_names = 0
	trigger_count = 0
	delete triggers
	section = ""
}

# escape_pipe protects a markdown-table hazard: one committed command in the
# live registry contains a literal "|" inside a `-run 'Test(A|B|C)'` regex
# alternation, which would otherwise be read as a new table column.
function escape_pipe(s) {
	gsub(/\|/, "\\|", s)
	return s
}

function render_row() {
	if (id == "") {
		print "ci-gates-doc-parse: FATAL: a record flushed with an empty id" > "/dev/stderr"
		exit 1
	}

	if (category == "" && reason != "") {
		# Alias entry.
		name_cell = "*(alias — " escape_pipe(reason) ")*"
		category_cell = "—"; tier_cell = "—"; blocking_cell = "—"
		command_cell = "—"; ci_cell = "—"; triggers_cell = "—"
	} else {
		name_cell = escape_pipe(name)
		category_cell = (category != "" ? category : "—")
		tier_cell = (tier != "" ? tier : "—")
		blocking_cell = (blocking != "" ? blocking : "—")
		if (command != "") {
			command_cell = "`" escape_pipe(command) "`"
			if (test_command != "" && test_command != command) {
				command_cell = command_cell "<br>then self-test: `" escape_pipe(test_command) "`"
			}
		} else if (test_command != "") {
			command_cell = "— (no primary command; self-test only: `" escape_pipe(test_command) "`)"
		} else if (ci_only_reason != "") {
			command_cell = "— (CI-only: " escape_pipe(ci_only_reason) ")"
		} else {
			command_cell = "—"
		}
		if (workflow != "") {
			ci_cell = workflow
			# Prefer ci.check_names when the gate declares them. For a matrix
			# job the `job:` key is NOT what GitHub emits -- a job keyed
			# "fault-injection" with a 4-way matrix publishes
			# "fault-injection (shard 1/4)" and three siblings, so rendering
			# the key alone names a check that never appears on a pull
			# request. check_names is the gate's own list of the concrete
			# names, validated against the expanded matrix by
			# go/tools/internal/cigates/drift.go, so it is the accurate thing to show
			# a reader who is looking for the check on their PR.
			if (check_name_count > 0) {
				ci_cell = ci_cell " / " escape_pipe(check_names)
			} else if (job != "") {
				ci_cell = ci_cell " / " escape_pipe(job)
			}
		} else {
			ci_cell = "—"
		}
		if (trigger_count > 0) {
			sample = ""
			shown = trigger_count
			if (shown > 3) {
				shown = 3
			}
			for (i = 1; i <= shown; i++) {
				sample = sample (i > 1 ? ", " : "") triggers[i]
			}
			if (trigger_count > shown) {
				sample = sample ", …"
			}
			triggers_cell = trigger_count " path(s): " escape_pipe(sample)
		} else {
			triggers_cell = "—"
		}
	}

	printf "| `%s` | %s | %s | %s | %s | %s | %s | %s |\n", \
		id, name_cell, category_cell, tier_cell, blocking_cell, \
		command_cell, ci_cell, triggers_cell
}

# A new gate record starts. Render whatever record was in progress first.
/^  - id: / {
	if (have_record) {
		render_row()
	}
	reset_record()
	have_record = 1
	records_seen++
	id = $0
	sub(/^  - id: /, "", id)
	next
}

# The non_gate_workflows section uses `  - file:` entries (not gate records) and
# each carries its own `reason:`. Without this rule those reason lines keep
# matching `/^    reason: / && have_record` and overwrite the reason of the LAST
# gate/alias record — which is still open because no new `  - id:` follows it —
# so that record renders with a non_gate_workflows reason (the refresh-cassettes
# leak). Flush the pending record and stop field capture at the first
# `  - file:` so nothing past the gate/alias records bleeds in.
/^  - file: / {
	if (have_record) {
		render_row()
		have_record = 0
	}
	next
}

/^    name: / && have_record {
	name = $0; sub(/^    name: /, "", name); next
}
/^    category: / && have_record {
	category = $0; sub(/^    category: /, "", category); next
}
/^    tier: / && have_record {
	tier = $0; sub(/^    tier: /, "", tier); next
}
/^    blocking: / && have_record {
	blocking = $0; sub(/^    blocking: /, "", blocking); next
}
/^    reason: / && have_record {
	reason = $0; sub(/^    reason: /, "", reason); gsub(/^"|"$/, "", reason); next
}
/^    ci_only_reason: / && have_record {
	ci_only_reason = $0; sub(/^    ci_only_reason: /, "", ci_only_reason); gsub(/^"|"$/, "", ci_only_reason); next
}
/^    triggers:/ && have_record {
	section = "triggers"; next
}
/^    local:/ && have_record {
	section = "local"; next
}
/^    ci:/ && have_record {
	section = "ci"; next
}
/^    requirements:/ && have_record {
	section = "requirements"; next
}
/^    [a-z_]+:/ && have_record {
	# Any other 4-space-indented key (ci_only_reason, hook_id, …) closes
	# whichever list/section was open, so trigger accumulation cannot leak
	# past its own block.
	section = ""; in_check_names = 0; next
}

section == "triggers" && /^      - "/ && have_record {
	v = $0; sub(/^      - "/, "", v); sub(/"$/, "", v)
	trigger_count++
	triggers[trigger_count] = v
	next
}
section == "local" && /^      command: / && have_record {
	command = $0; sub(/^      command: /, "", command); gsub(/^"|"$/, "", command); next
}
section == "local" && /^      test_command: / && have_record {
	test_command = $0; sub(/^      test_command: /, "", test_command); gsub(/^"|"$/, "", test_command); next
}
section == "ci" && /^      workflow: / && have_record {
	in_check_names = 0
	workflow = $0; sub(/^      workflow: /, "", workflow); gsub(/^"|"$/, "", workflow); next
}
section == "ci" && /^      job: / && have_record {
	in_check_names = 0
	job = $0; sub(/^      job: /, "", job); gsub(/^"|"$/, "", job); next
}

# ci.check_names entries are `        - "name"` list items under the
# `      check_names:` key. Gated on an explicit in_check_names flag rather than
# on the 8-space indent alone: indent alone is true of every 8-space list item
# in the ci section, and today check_names is the only such sequence, so a
# future nested list under `ci:` would silently be read as check names. The flag
# is set by the key. What CLOSES it, in the order a line hits these rules: the
# workflow:/job: rules below clear it themselves (they `next`, so they never
# reach the generic 6-space rule), the generic 6-space ci-key rule clears it and
# deliberately does NOT `next`, and the 4-space-key rule that ends the whole ci
# section clears it too -- that RULE is what separates one gate record from the
# next, since every gate opens with 4-space keys. Be precise about which CLEARS
# earn their keep, because mutation says only one does: removing the guard from
# the item rule is caught, while removing the `in_check_names = 0` from either
# reset_record() or the 4-space-key rule changes no output at all -- the latter
# because `section = ""` on that same rule already disarms the item rule. Both
# are belt-and-braces. The guard case in scripts/tests/test-generate-ci-gates-doc.sh
# pins the item-rule guard and the cross-gate behaviour, and does not pretend to
# cover the two redundant assignments.
section == "ci" && /^      check_names:/ && have_record {
	in_check_names = 1
	next
}

# Any OTHER 6-space key inside ci closes the check_names list. Ordering matters:
# this sits after the check_names: rule (which `next`s) and before the item
# rule, so the key that opens the list is not the key that closes it. The
# workflow:/job: rules above also `next`, so they clear the flag themselves
# rather than falling through to here -- which is why the assignment appears in
# three places and not one.
section == "ci" && /^      [a-z_]+:/ && have_record {
	in_check_names = 0
}

section == "ci" && in_check_names && /^        - "/ && have_record {
	check_name = $0
	sub(/^        - /, "", check_name)
	gsub(/^"|"$/, "", check_name)
	if (check_name_count > 0) {
		check_names = check_names ", "
	}
	check_names = check_names check_name
	check_name_count++
	next
}

END {
	# A record is still open only when no `  - file:` (non_gate_workflows) block
	# followed the last gate/alias record; flush it. `records_seen` (never reset)
	# is the real empty-registry signal — have_record can legitimately be 0 here
	# because the `  - file:` rule flushes and closes the final record.
	if (have_record) {
		render_row()
	}
	if (records_seen == 0) {
		print "ci-gates-doc-parse: FATAL: no gate records found (empty or malformed registry)" > "/dev/stderr"
		exit 1
	}
}
