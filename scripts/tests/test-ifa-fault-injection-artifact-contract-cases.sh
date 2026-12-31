#!/usr/bin/env bash
# IFA fault diagnostic upload contract and mutation cases.
# The parent mirror defines fail(), repo_root, script, and diagnostics_lib.
# shellcheck disable=SC2034,SC2154

# Check the upload step's own condition, not a free-floating mention of the
# failure guard elsewhere in the workflow. A plan selector may wrap the
# guard, but it must remain a top-level AND term so diagnostics upload cannot
# start after a successful fault shard.
ifa_fault_upload_is_failure_only() {
	local workflow_text="$1" upload_step condition guard suffix
	[[ "$(printf '%s\n' "${workflow_text}" | rg -c '^      - name: Upload fault-injection diagnostics$')" == 1 ]] || return 1
	upload_step="$(printf '%s\n' "${workflow_text}" | awk '
		/^      - name: Upload fault-injection diagnostics$/ { inside = 1; next }
		inside && /^      - name: / { exit }
		inside { print }
	')"
	condition="$(printf '%s\n' "${upload_step}" | rg '^        if: ')" || return 1
	[[ "${condition}" != *$'\n'* ]] || return 1
	condition="${condition#        if: }"
	guard="failure() && steps.fault_matrix.outcome == 'failure'"
	if [[ "${condition}" == "${guard}" || "${condition}" == "\${{ ${guard} }}" ]]; then
		return 0
	fi
	suffix=") && (${guard}) }}"
	[[ "${condition}" == '${{ ('* && "${condition}" == *"${suffix}" ]]
}

# Mutation cases pin the dangerous direction: a selector wrapper cannot turn
# the failure guard into an OR, drop it, or leave it on a different step.
test_ifa_fault_upload_condition_mutations() {
	local upload_name='      - name: Upload fault-injection diagnostics'
	local guard="failure() && steps.fault_matrix.outcome == 'failure'"
	local good_wrapped bad_or bad_missing bad_other_step
	good_wrapped="${upload_name}"$'\n'"        if: \${{ (github.event_name != 'pull_request' || selected) && (${guard}) }}"
	bad_or="${upload_name}"$'\n'"        if: \${{ selected || (${guard}) }}"
	bad_missing="${upload_name}"$'\n'"        if: \${{ selected }}"
	bad_other_step='      - name: Some other step'$'\n'"        if: \${{ ${guard} }}"$'\n'"${upload_name}"$'\n'"        uses: actions/upload-artifact@v7"
	ifa_fault_upload_is_failure_only "${good_wrapped}" || fail "wrapped fault upload failure guard was rejected"
	ifa_fault_upload_is_failure_only "${upload_name}"$'\n'"        if: ${guard}" \
		|| fail "unwrapped fault upload failure guard was rejected"
	if ifa_fault_upload_is_failure_only "${bad_or}"; then
		fail "fault upload OR condition can run after a successful shard"
	fi
	if ifa_fault_upload_is_failure_only "${bad_missing}"; then
		fail "fault upload with no failure guard was accepted"
	fi
	if ifa_fault_upload_is_failure_only "${bad_other_step}"; then
		fail "fault upload borrowed another step's failure guard"
	fi
}

ifa_fault_extract_job_block() {
	awk '
		/^  fault-injection:([[:space:]]|$)/ { inside = 1; print; next }
		inside && (/^  [A-Za-z0-9_-]+:([[:space:]]|$)/ || /^[^[:space:]#]/) { exit }
		inside { print }
	'
}

ifa_fault_check_diagnostic_teardown_order() {
	local workflow="$1"
	local job_block verify_line upload_line teardown_line
	job_block="$(ifa_fault_extract_job_block <"${workflow}")"
	[[ -n "${job_block}" ]] || return 1
	verify_line="$(printf '%s\n' "${job_block}" | rg -n -- '^      - name: Verify fault-injection diagnostic completeness$' | cut -d: -f1)" || true
	upload_line="$(printf '%s\n' "${job_block}" | rg -n -- '^      - name: Upload fault-injection diagnostics$' | cut -d: -f1)" || true
	teardown_line="$(printf '%s\n' "${job_block}" | rg -n -- '^      - name: Tear down Docker services$' | cut -d: -f1)" || true
	[[ "${verify_line}" =~ ^[0-9]+$ && "${upload_line}" =~ ^[0-9]+$ && "${teardown_line}" =~ ^[0-9]+$ ]] || return 1
	[[ "${verify_line}" -lt "${upload_line}" && "${upload_line}" -lt "${teardown_line}" ]]
}

test_ifa_fault_teardown_order_mutation() (
	local case_dir
	case_dir="$(mktemp -d -t ifa-fault-teardown-order.XXXXXX)"
	trap 'rm -rf "${case_dir}"' EXIT
	cat >"${case_dir}/missing_fault_teardown.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Verify fault-injection diagnostic completeness
      - name: Upload fault-injection diagnostics
  ifa-scheduled: # daily proofs
    steps:
      - name: Tear down Docker services
YAML
	cat >"${case_dir}/good_with_later_job.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Verify fault-injection diagnostic completeness
      - name: Upload fault-injection diagnostics
      - name: Tear down Docker services
  ifa-scheduled: # daily proofs
    steps:
      - name: Something else
YAML
	cat >"${case_dir}/commented_teardown.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Verify fault-injection diagnostic completeness
      # - name: Upload fault-injection diagnostics
      - name: Tear down Docker services
      - name: Upload fault-injection diagnostics
YAML
	cat >"${case_dir}/top_level_key_after_fault.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Verify fault-injection diagnostic completeness
      - name: Upload fault-injection diagnostics
defaults:
    steps:
      - name: Tear down Docker services
YAML
	cat >"${case_dir}/duplicate_verify_step.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Verify fault-injection diagnostic completeness
      - name: Upload fault-injection diagnostics
      - name: Tear down Docker services
      - name: Verify fault-injection diagnostic completeness
YAML
	if ifa_fault_check_diagnostic_teardown_order "${case_dir}/missing_fault_teardown.yml"; then
		fail "a later job's Tear down Docker services step cannot satisfy fault-injection's teardown contract"
	fi
	if ifa_fault_check_diagnostic_teardown_order "${case_dir}/commented_teardown.yml"; then
		fail "a commented Upload step cannot satisfy fault-injection's teardown order contract"
	fi
	if ifa_fault_check_diagnostic_teardown_order "${case_dir}/top_level_key_after_fault.yml"; then
		fail "a top-level YAML key after fault-injection cannot satisfy fault-injection's teardown contract"
	fi
	if ifa_fault_check_diagnostic_teardown_order "${case_dir}/duplicate_verify_step.yml"; then
		fail "a duplicate Verify fault-injection diagnostic completeness step must fail closed"
	fi
	ifa_fault_check_diagnostic_teardown_order "${case_dir}/good_with_later_job.yml" \
		|| fail "fault-injection teardown order check failed when followed by a commented sibling job"
)

test_ifa_fault_failure_artifact_contract() {
	local workflow="${repo_root}/.github/workflows/ifa-proofs.yml"
	local fragment="${repo_root}/specs/ci/pr-workflows.d/ifa-proofs.yml"
	local caller="${repo_root}/.github/workflows/test.yml"
	local needle shard_n
	shard_n="$(rg --only-matching --replace '$1' '^readonly IFA_FAULT_SHARD_DEFAULT_N=([0-9]+)$' "${repo_root}/scripts/lib/ifa/fault-shard.sh")" \
		|| fail "could not read IFA_FAULT_SHARD_DEFAULT_N"
	for needle in \
		"run: bash scripts/verify/ifa-fault-injection.sh --keep --shard \"\${IFA_FAULT_SHARD}/${shard_n}\"" \
		'uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2' \
		'name: ifa-fault-injection-shard-${{ matrix.shard }}-attempt-${{ github.run_attempt }}-failure' \
		'/tmp/ifa-fault-injection.*/graph-*.dump' \
		'/tmp/ifa-fault-injection.*/graph-manifest.tsv' \
		'/tmp/ifa-fault-injection.*/work-items.csv' \
		'/tmp/ifa-fault-injection.*/gcp-facts.jsonl' \
		'/tmp/ifa-fault-injection.*/fault-restart-backend.json' \
		'/tmp/ifa-fault-injection.*/restart-watch-result' \
		'/tmp/ifa-fault-injection.*/fault-restart-backend.json.restart-sentinel.trigger.json' \
		'/tmp/ifa-fault-injection.*/backend-image.txt' \
		'/tmp/ifa-fault-injection.*/backend-compose-config.json' \
		'/tmp/ifa-fault-injection.*/backend-container.json' \
		'/tmp/ifa-fault-injection.*/backend-runtime-image.json' \
		'/tmp/ifa-fault-injection.*/backend-provenance.json' \
		'/tmp/ifa-fault-injection.*/backend-environment.txt' \
		'/tmp/ifa-fault-injection.*/diagnostics-manifest.tsv' \
		'/tmp/ifa-fault-injection.*/diagnostics-complete' \
		'/tmp/ifa-fault-injection.*/current-cell' \
		'/tmp/ifa-fault-injection.*/logs/*.log' \
		'/tmp/ifa-fault-injection.*/logs/expirelease-barrier.*' \
		'/tmp/ifa-fault-injection.*/logs/*-kill-snapshot.txt' \
		'if-no-files-found: error' \
		'retention-days: 7'; do
		rg --fixed-strings --quiet -- "${needle}" "${workflow}" \
			|| fail "fault workflow does not preserve diagnostic artifact: ${needle}"
	done
	ifa_fault_upload_is_failure_only "$(cat "${workflow}")" \
		|| fail "fault diagnostic upload can run without a failed fault matrix"
	# Exercise the workflow's actual marker glob against representative files.
	# It must preserve failed holds as well as successful expiry/replacement,
	# without selecting unrelated files from the log directory.
	local marker_glob marker_dir marker selected
	marker_glob="$(awk '/^            \/tmp\/ifa-fault-injection\.\*\/logs\/expirelease-barrier\./ {sub(/^.*\/logs\//, ""); print}' "${workflow}")"
	[[ "${marker_glob}" == 'expirelease-barrier.*' ]] || fail "lease-expiry marker upload glob drifted"
	marker_dir="$(mktemp -d)"
	for marker in held.json expired.json replacement.json finished.json release owner; do
		: >"${marker_dir}/expirelease-barrier.${marker}"
	done
	: >"${marker_dir}/unrelated-private.json"
	selected=0
	for marker in "${marker_dir}"/*; do
		# shellcheck disable=SC2053 # Test the upload glob, not a literal filename.
		if [[ "${marker##*/}" == ${marker_glob} ]]; then
			selected=$((selected + 1))
		fi
	done
	rm -rf "${marker_dir}"
	[[ "${selected}" -eq 6 ]] || fail "lease-expiry upload omitted markers or included unrelated data"
	# #6162 follow-up: a literal per-cell name here (instead of the glob above)
	# would silently drop every OTHER cell's graph-<cell>.dump (expirelease,
	# killworker, etc.) from the uploaded artifact.
	if rg --fixed-strings --quiet -- '/tmp/ifa-fault-injection.*/graph-baseline.dump' "${workflow}"; then
		fail "fault workflow pins a literal per-cell dump name again instead of the graph-*.dump glob"
	fi
	rg --fixed-strings --quiet -- 'FAULT_COMPOSE_PROJECT: eshu-ifa-fault-injection-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.shard }}' "${workflow}" \
		|| fail "fault job does not pin a stable per-shard Compose project"
	rg --fixed-strings --quiet -- 'bash scripts/ci/compose.sh -p "${FAULT_COMPOSE_PROJECT}" -f eshu-deploy/compose/docker-compose.neo4j.yml -- down -v' "${workflow}" \
		|| fail "workflow teardown does not target the retained fault stack"
	rg --fixed-strings --quiet -- 'name: Verify fault-injection diagnostic completeness' "${workflow}" \
		|| fail "workflow does not fail closed when diagnostic collection is incomplete"
	rg --fixed-strings --quiet -- 'run: bash scripts/ci/verify-ifa-fault-diagnostics-complete.sh' "${workflow}" \
		|| fail "workflow does not call the diagnostic completeness helper"
	ifa_fault_check_diagnostic_teardown_order "${workflow}" \
		|| fail "diagnostic verify/upload/teardown ordering is unsafe"
	test_ifa_fault_teardown_order_mutation

	rg --fixed-strings --quiet -- 'ifa_fault_capture_failure_preserving_status "${status}"' "${cleanup_lib}" \
		|| fail "cleanup does not use the executable exit-status-preservation seam"
	rg --fixed-strings --quiet -- '"${use_compose:-0}" "${ESHU_POSTGRES_DSN:-}" "${bin_dir:-}"' "${cleanup_lib}" \
		|| fail "cleanup does not pass the built graph-dump binary to failure diagnostics"
	rg --fixed-strings --quiet -- 'bash scripts/ci/compose.sh -p "${compose_project}" -f "${compose_file}" -- logs --no-color' "${diagnostics_lib}" \
		|| fail "failure diagnostics do not retain complete Compose service logs"
	rg --fixed-strings --quiet -- 'COPY (SELECT work_item_id, stage, domain, scope_id, generation_id, status, attempt_count, lease_owner, claim_until, last_attempt_at, next_attempt_at, reopened_at, created_at, updated_at, failure_class, failure_message' "${diagnostics_lib}" \
		|| fail "failure diagnostics do not retain durable work-item state"
	for kill_evidence in "logs/reducer-\${current_cell}-before.log" "logs/reducer-\${current_cell}-after.log" "logs/\${current_cell}-kill-snapshot.txt" '*-lock-"${current_cell}".log'; do
		rg --fixed-strings --quiet -- "${kill_evidence}" "${diagnostics_lib}" \
			|| fail "failure diagnostics do not retain generic kill-window evidence: ${kill_evidence}"
	done
	local envelope_field ledger_nornicdb_image
	for envelope_field in fact_id scope_id generation_id fact_kind stable_fact_key schema_version \
		collector_kind fencing_token source_confidence source_system source_fact_key source_uri \
		source_record_id observed_at ingested_at is_tombstone payload; do
		rg --fixed-strings --quiet -- "'${envelope_field}', ${envelope_field}" "${diagnostics_lib}" \
			|| fail "failure diagnostics omit fact envelope field ${envelope_field}"
	done
	rg --fixed-strings --quiet -- "fact_kind IN ('gcp_cloud_resource', 'gcp_cloud_relationship')" "${diagnostics_lib}" \
		|| fail "failure diagnostics do not retain the durable GCP fact inputs"
	rg --fixed-strings --quiet -- 'backend_source_revision: "unavailable"' "${diagnostics_lib}" \
		|| fail "failure diagnostics do not record unavailable backend source revision honestly"
	# The accepted NornicDB image is the CI image ledger's runtime pin, so a
	# ledger repin that skips the diagnostics profile fails here (#11706).
	ledger_nornicdb_image="$(jq -er '[.runtime_allowlist[] | select(test("/nornicdb-amd64-cpu:"))] | if length == 1 then .[0] else error("expected exactly one NornicDB runtime pin") end' "${repo_root}/specs/ci/images.v1.json")" \
		|| fail "the CI image ledger does not carry exactly one NornicDB runtime pin"
	rg --fixed-strings --quiet -- "${ledger_nornicdb_image}" "${diagnostics_lib}" \
		|| fail "failure diagnostics do not require the CI image ledger's immutable backend index"
	rg --fixed-strings --quiet -- 'config --format json' "${diagnostics_lib}" \
		|| fail "diagnostics do not derive backend provenance from rendered Compose config"
	rg --fixed-strings --quiet -- 'NORNICDB_(NO_AUTH|DATA_DIR|HTTP_PORT|BOLT_PORT|ASYNC_WRITES_ENABLED|' "${diagnostics_lib}" \
		|| fail "NornicDB environment capture is not an explicit allowlist"
	rg --fixed-strings --quiet -- 'command -v gtimeout' "${diagnostics_lib}" \
		|| fail "bounded diagnostics do not support macOS coreutils"
	rg --fixed-strings --quiet -- "perl -e 'alarm shift; exec @ARGV or exit 127'" "${diagnostics_lib}" \
		|| fail "bounded diagnostics do not support stock macOS"
	if rg --fixed-strings --quiet -- "rg '^NORNICDB_'" "${diagnostics_lib}"; then
		fail "NornicDB environment capture reverted to an open prefix match"
	fi
	rg --fixed-strings --quiet -- '- go/internal/storage/cypher/fault/executor/*.go' "${fragment}" \
		|| fail "PR fragment does not trigger on every fault-executor module"
	rg --quiet '^  synchronize: true$' "${fragment}" &&
	rg --quiet 'call-ifa-proofs:.*uses: ./\.github/workflows/ifa-proofs.yml' "${caller}" &&
	rg --quiet "if: .*contains\(fromJSON\(inputs.plan_jobs || '\[\]'\), 'fault-injection'\)" "${workflow}" \
		|| fail "planned PR does not route fault injection to the selected job"
	rg --fixed-strings --quiet --glob 'gates-*.yaml' -- '"go/internal/storage/cypher/fault/executor/*.go"' "${repo_root}/specs/ci/gates.d" \
		|| fail "CI registry does not trigger on every fault-executor module"
}

# test_ifa_fault_injection_go_mod_prewarm (#6162 follow-up): pre-warm the Go
# module cache with the shared download-only retry helper between setup-go and
# the first build/test step, so a dropped proxy stream surfaces here instead
# of as a fault- or race-shaped red (#6075's failure mode; runs 34627429845,
# 34007134864, 33551099795, 34370706054).
ifa_fault_prewarm_step_has_retry() {
	local workflow_text="$1" count step
	count="$(printf '%s\n' "${workflow_text}" | rg -c -- '^      - name: Pre-warm Go modules$')" || true
	[[ "${count}" == "1" ]] || return 1
	step="$(printf '%s\n' "${workflow_text}" | awk '
		/^      - name: Pre-warm Go modules$/ { inside = 1; step = ""; next }
		inside && /^      - / { inside = 0 }
		inside { step = step $0 "\n" }
		END { printf "%s", step }
	')"
	printf '%s\n' "${step}" | rg --quiet --fixed-strings --line-regexp -- '        run: scripts/ci/go-mod-download-retry.sh'
}

ifa_fault_check_go_mod_prewarm_workflow() {
	local workflow="$1"
	local job_block setup_line prewarm_line unit_test_line shard_line
	job_block="$(ifa_fault_extract_job_block <"${workflow}")"
	[[ -n "${job_block}" ]] || return 1
	setup_line="$(printf '%s\n' "${job_block}" | rg -n -- '^      - name: Set up Go$' | cut -d: -f1)" || true
	prewarm_line="$(printf '%s\n' "${job_block}" | rg -n -- '^      - name: Pre-warm Go modules$' | cut -d: -f1)" || true
	unit_test_line="$(printf '%s\n' "${job_block}" | rg -n -- '^      - name: Run tagged fault-classification unit tests$' | cut -d: -f1)" || true
	shard_line="$(printf '%s\n' "${job_block}" | rg -n -- '^      - name: Run Ifa fault-injection matrix shard' | cut -d: -f1)" || true
	[[ "${setup_line}" =~ ^[0-9]+$ && "${prewarm_line}" =~ ^[0-9]+$ && "${unit_test_line}" =~ ^[0-9]+$ && "${shard_line}" =~ ^[0-9]+$ ]] || return 1
	[[ "${setup_line}" -lt "${prewarm_line}" && "${prewarm_line}" -lt "${unit_test_line}" && "${unit_test_line}" -lt "${shard_line}" ]] || return 1
	ifa_fault_prewarm_step_has_retry "${job_block}"
}

test_ifa_fault_prewarm_step_mutation() (
	local good bad bad_id_step earlier_good_fault_missing case_dir
	good=$'      - name: Pre-warm Go modules\n        if: ${{ selected }}\n        run: scripts/ci/go-mod-download-retry.sh\n      - name: Run unit tests'
	bad=$'      - name: Pre-warm Go modules\n        if: ${{ selected }}\n      - name: Later step\n        run: scripts/ci/go-mod-download-retry.sh'
	bad_id_step=$'      - name: Pre-warm Go modules\n        if: ${{ selected }}\n      - id: next\n        run: scripts/ci/go-mod-download-retry.sh'
	earlier_good_fault_missing=$'      - name: Pre-warm Go modules\n        run: scripts/ci/go-mod-download-retry.sh\n      - name: Run other job\n      - name: Pre-warm Go modules\n        if: ${{ selected }}\n      - name: Run fault unit tests'
	ifa_fault_prewarm_step_has_retry "${good}" || fail "pre-warm step with queue condition was rejected"
	if ifa_fault_prewarm_step_has_retry "${bad}"; then
		fail "a later step cannot satisfy the pre-warm retry-helper contract"
	fi
	if ifa_fault_prewarm_step_has_retry "${bad_id_step}"; then
		fail "a later non-name step cannot satisfy the pre-warm retry-helper contract"
	fi
	if ifa_fault_prewarm_step_has_retry "${earlier_good_fault_missing}"; then
		fail "an earlier job's pre-warm cannot satisfy the fault job's pre-warm contract"
	fi
	case_dir="$(mktemp -d -t ifa-fault-prewarm-mut.XXXXXX)"
	trap 'rm -rf "${case_dir}"' EXIT
	cat >"${case_dir}/later_job_has_prewarm.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Set up Go
      - name: Pre-warm Go modules
        run: true
      - name: Run tagged fault-classification unit tests
      - name: Run Ifa fault-injection matrix shard (fresh stack per cell)
  ifa-scheduled: # daily proofs
    steps:
      - name: Set up Go
      - name: Pre-warm Go modules
        run: scripts/ci/go-mod-download-retry.sh
YAML
	cat >"${case_dir}/good_with_broken_later_job.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Set up Go
      - name: Pre-warm Go modules
        run: scripts/ci/go-mod-download-retry.sh
      - name: Run tagged fault-classification unit tests
      - name: Run Ifa fault-injection matrix shard (fresh stack per cell)
  ifa-scheduled: # daily proofs
    steps:
      - name: Set up Go
      - name: Pre-warm Go modules
        run: true
YAML
	cat >"${case_dir}/duplicate_prewarm_in_fault_job.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Set up Go
      - name: Pre-warm Go modules
        run: true
      - name: Run tagged fault-classification unit tests
      - name: Run Ifa fault-injection matrix shard (fresh stack per cell)
      - name: Pre-warm Go modules
        run: scripts/ci/go-mod-download-retry.sh
YAML
	cat >"${case_dir}/commented_early_prewarm.yml" <<'YAML'
jobs:
  fault-injection:
    steps:
      - name: Set up Go
      # - name: Pre-warm Go modules
      - name: Run tagged fault-classification unit tests
      - name: Run Ifa fault-injection matrix shard (fresh stack per cell)
      - name: Pre-warm Go modules
        run: scripts/ci/go-mod-download-retry.sh
YAML
	if ifa_fault_check_go_mod_prewarm_workflow "${case_dir}/later_job_has_prewarm.yml"; then
		fail "a later job's pre-warm cannot satisfy fault-injection's pre-warm contract"
	fi
	ifa_fault_check_go_mod_prewarm_workflow "${case_dir}/good_with_broken_later_job.yml" \
		|| fail "a broken later job distorted fault-injection's valid pre-warm contract"
	if ifa_fault_check_go_mod_prewarm_workflow "${case_dir}/duplicate_prewarm_in_fault_job.yml"; then
		fail "a duplicate Pre-warm Go modules step after the shard cannot satisfy fault-injection's pre-warm contract"
	fi
	if ifa_fault_check_go_mod_prewarm_workflow "${case_dir}/commented_early_prewarm.yml"; then
		fail "a commented Pre-warm Go modules line cannot satisfy fault-injection's pre-warm ordering contract"
	fi
)

test_ifa_fault_injection_go_mod_prewarm() {
	local workflow="${repo_root}/.github/workflows/ifa-proofs.yml"
	ifa_fault_check_go_mod_prewarm_workflow "${workflow}" \
		|| fail "fault-injection job does not pre-warm Go modules with the shared retry helper between setup-go and its first go build/test step"
}
