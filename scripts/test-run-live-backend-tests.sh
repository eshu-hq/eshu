#!/usr/bin/env bash
# Static test for scripts/run-live-backend-tests.sh (#6784 slice B).
# Exercises argument parsing (both --flag value and --flag=value forms),
# the pinned-image drift check against the compose files, the ledger
# target extraction, and the failure modes that must stay loud — all
# without a Docker daemon, via ESHU_LIVE_RUNNER_SELFTEST=1 probes and
# stub binaries on PATH (no containers, no network).
# Fast, credential-free, Docker-free, network-free.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
script="${repo_root}/scripts/run-live-backend-tests.sh"
targets="${repo_root}/scripts/lib/live_backend_test_targets.py"
ledger="${repo_root}/specs/live-tests.v1.yaml"
# Backend stacks moved to eshu-deploy under #8871: pin drift is asserted
# against the ESHU_DEPLOY_CHECKOUT checkout (CI pins the extraction commit).
: "${ESHU_DEPLOY_CHECKOUT:?ESHU_DEPLOY_CHECKOUT must point at an eshu-hq/eshu-deploy checkout}"
deploy_compose_dir="${ESHU_DEPLOY_CHECKOUT}/compose"

fail() {
	printf 'test-run-live-backend-tests: %s\n' "$*" >&2
	exit 1
}

[[ "$(wc -l <"${BASH_SOURCE[0]}" | tr -d '[:space:]')" -lt 500 ]] ||
	fail "test script must stay under 500 lines"
[[ -x "${script}" ]] || fail "runner missing or not executable"
[[ -f "${targets}" ]] || fail "target extractor missing"
[[ -f "${ledger}" ]] || fail "ledger missing"
bash -n "${script}" || fail "runner fails bash -n"

probe() {
	ESHU_LIVE_RUNNER_SELFTEST=1 bash "${script}" "$@" 2>&1
}

# ── GREEN: defaults parse ────────────────────────────────────────────────
out="$(probe)" || fail "default invocation failed"
[[ "${out}" == *"backend=both tags=live_nornicdb_answer_truth keep=0 use_compose=1"* ]] ||
	fail "unexpected defaults: ${out}"

# ── GREEN: space form parses identically to equals form ──────────────────
out="$(probe --backend nornicdb --tags foo --keep --no-compose)" || fail "space-form args failed"
[[ "${out}" == *"backend=nornicdb tags=foo keep=1 use_compose=0"* ]] ||
	fail "unexpected space-form parse: ${out}"
out="$(probe --backend=nornicdb --tags=foo)" || fail "equals-form args failed"
[[ "${out}" == *"backend=nornicdb tags=foo keep=0 use_compose=1"* ]] ||
	fail "unexpected equals-form parse: ${out}"

# ── RED: unknown flag and bad backend stay loud ──────────────────────────
probe --bogus >/dev/null 2>&1 && fail "unknown argument passed"
probe --backend oracle >/dev/null 2>&1 && fail "bad backend passed"
probe --backend >/dev/null 2>&1 && fail "missing --backend value passed"

# ── RED: unexpected CI tag fails extraction, not silent green ─────────────
# (a ci row with a different build tag would make go test -run match zero
# tests and exit 0; the extractor rejects it so promotion stays a ledger edit)
seed_dir="$(mktemp -d)"
trap 'rm -rf "${seed_dir}"' EXIT
flat_ledger="${seed_dir}/flat-ledger.yaml"
python3 "${repo_root}/scripts/lib/live_tests_registry.py" flatten "${ledger}" >"${flat_ledger}"
sed 's/^    tag: live_nornicdb_answer_truth$/    tag: bogus_future_tag/' "${flat_ledger}" >"${seed_dir}/ledger.yaml"
tag_err="$(python3 "${targets}" "${seed_dir}/ledger.yaml" "${repo_root}" 2>&1)" && fail "wrong-tag ci row accepted"
[[ "${tag_err}" == *"unexpected tag"* ]] || fail "wrong-tag rejection names no tag: ${tag_err}"

# ── RED: unquoted '#' in a reason fails extraction, not silent truncation ──
# (a YAML `#` after whitespace opens a comment: the row regex sees the full
# line while a real parser truncates it, so the extractor must fail loud)
awk '/^    reason: deterministic seeded answer-truth proof; runs on both backends in the live-backend CI job$/ && !changed { print "    reason: seeded RED for the truncation guard #7425"; changed = 1; next } { print } END { if (!changed) exit 1 }' "${flat_ledger}" >"${seed_dir}/ledger-truncated.yaml" ||
	fail "reason seed anchor not found in the flattened live-test ledger"
trunc_err="$(python3 "${targets}" "${seed_dir}/ledger-truncated.yaml" "${repo_root}" 2>&1)" && fail "truncated-reason ci row accepted"
[[ "${trunc_err}" == *"unquoted '#'"* ]] || fail "truncation rejection names no cause: ${trunc_err}"

# ── RED: extractor crash dies naming extraction, not "no targets" ─────────
# (mapfile succeeds even when the process substitution fails, so the runner
# must capture the extractor failure explicitly)
mkdir -p "${seed_dir}/fakebin"
printf '#!/usr/bin/env bash\nexit 1\n' >"${seed_dir}/fakebin/python3"
chmod +x "${seed_dir}/fakebin/python3"
extract_err="$(PATH="${seed_dir}/fakebin:${PATH}" ESHU_LIVE_RUNNER_SELFTEST=plan bash "${script}" --backend both 2>&1)" &&
	fail "extractor crash produced a plan"
[[ "${extract_err}" == *"could not extract live-test targets"* ]] ||
	fail "extractor crash misreported: ${extract_err}"

# ── RED: failed up tears down its half-started stack ──────────────────────
# (the EXIT trap only knows stacks recorded after a successful start, so
# the up-failure branch must compose_down before dying; stubbed docker:
# `up` leaves a marker then fails, `down` clears it — no daemon involved)
# Every Compose call goes through scripts/ci/compose.sh, which reads
# GITHUB_ACTIONS, ESHU_CI_IMAGES and the five ledger pins. CI sets all of them
# for the whole job and a laptop sets none, so the seed sets or clears each one
# itself and runs under both polarities: CI image mode on (the stub renders one
# covered image, as the wrapper needs) and off (the variables removed).
cat >"${seed_dir}/fakebin/docker" <<'STUB'
#!/usr/bin/env bash
if [[ "$*" == *"config --format json"* ]]; then printf '%s\n' "${FAKE_DOCKER_RENDER}"; exit 0; fi
for a in "$@"; do
	if [[ "${a}" == "up" ]]; then touch "${ESHU_LIVE_RUNNER_STUB_MARKER}"; exit 1; fi
	if [[ "${a}" == "down" ]]; then rm -f "${ESHU_LIVE_RUNNER_STUB_MARKER}"; exit 0; fi
done
exit 0
STUB
chmod +x "${seed_dir}/fakebin/docker"
# The extraction-crash seed above left a failing python3 stub behind;
# this seed needs real extraction, so drop it (docker stays stubbed).
rm -f "${seed_dir}/fakebin/python3"
export ESHU_LIVE_RUNNER_STUB_MARKER="${seed_dir}/partial-stack"
ci_pins=()
while IFS= read -r pin; do ci_pins+=("${pin}"); done < <(
	python3 "${repo_root}/scripts/lib/ci_image_pins.py" "${repo_root}/specs/ci-images.v1.json")
[[ "${#ci_pins[@]}" -eq 5 ]] || fail "expected five CI image pins in the ledger, found ${#ci_pins[@]}"
for polarity in off on; do
	rm -f "${ESHU_LIVE_RUNNER_STUB_MARKER}"
	if [[ "${polarity}" == on ]]; then
		mode=(GITHUB_ACTIONS=true ESHU_CI_IMAGES=1 "${ci_pins[@]}")
	else
		mode=(-u GITHUB_ACTIONS -u ESHU_CI_IMAGES)
	fi
	up_err="$(env "${mode[@]}" PATH="${seed_dir}/fakebin:${PATH}" \
		FAKE_DOCKER_RENDER='{"services":{"db":{"image":"postgres:18-alpine"}}}' \
		bash "${script}" --backend nornicdb 2>&1)" &&
		fail "failed up did not die (CI image mode ${polarity})"
	[[ "${up_err}" == *"could not start nornicdb stack"* ]] ||
		fail "failed up misreported (CI image mode ${polarity}): ${up_err}"
	[[ ! -f "${ESHU_LIVE_RUNNER_STUB_MARKER}" ]] ||
		fail "failed up littered its half-started stack (CI image mode ${polarity})"
done

# ── Neo4j runs on the Docker host's native platform (#7353) ──────────────
# (the pinned image is a multi-arch index; forcing linux/amd64 on an arm64
# host ran the JVM under emulation and made cold planning blow the 10s
# entity-context budget. An explicit NEO4J_PLATFORM still wins, and an
# unknown or unreadable arch leaves the compose file's own default.)
mkdir -p "${seed_dir}/archbin"
cat >"${seed_dir}/archbin/docker" <<'EOF'
#!/usr/bin/env bash
[[ "$1" == "version" && -n "${ESHU_STUB_DOCKER_ARCH:-}" ]] || exit 1
printf '%s\n' "${ESHU_STUB_DOCKER_ARCH}"
EOF
chmod +x "${seed_dir}/archbin/docker"
# platform_probe <docker arch> [NEO4J_PLATFORM]: the platform the runner
# resolves for neo4j with a stubbed docker reporting that server arch.
platform_probe() {
	local -a override=(-u NEO4J_PLATFORM)
	[[ -z "${2:-}" ]] || override=("NEO4J_PLATFORM=$2")
	env "${override[@]}" PATH="${seed_dir}/archbin:${PATH}" ESHU_STUB_DOCKER_ARCH="$1" \
		ESHU_LIVE_RUNNER_SELFTEST=1 bash "${script}" --backend neo4j 2>&1 |
		{ rg '^neo4j_platform=' || true; } | cut -d= -f2-
}
for case in arm64=linux/arm64 aarch64=linux/arm64 amd64=linux/amd64 x86_64=linux/amd64 s390x= =; do
	arch="${case%%=*}"
	want="${case#*=}"
	got="$(platform_probe "${arch}")"
	[[ "${got}" == "${want}" ]] ||
		fail "docker arch '${arch}' resolved neo4j platform '${got}', want '${want}'"
done
got="$(platform_probe arm64 linux/amd64)"
[[ "${got}" == "linux/amd64" ]] || fail "explicit NEO4J_PLATFORM=linux/amd64 overridden to '${got}'"
# --backend nornicdb never starts Neo4j, so it must not probe docker at all.
probe_marker="${seed_dir}/docker-version-called"
cat >"${seed_dir}/archbin/docker" <<EOF
#!/usr/bin/env bash
touch "${probe_marker}"
printf 'arm64\n'
EOF
got="$(env -u NEO4J_PLATFORM PATH="${seed_dir}/archbin:${PATH}" ESHU_LIVE_RUNNER_SELFTEST=1 \
	bash "${script}" --backend nornicdb 2>&1 | { rg '^neo4j_platform=' || true; } | cut -d= -f2-)"
[[ ! -e "${probe_marker}" ]] || fail "--backend nornicdb probed docker for a neo4j platform"
[[ -z "${got}" ]] || fail "--backend nornicdb resolved neo4j platform '${got}', want none"
rg -q 'platform: \$\{NEO4J_PLATFORM:-linux/amd64\}' "${deploy_compose_dir}/docker-compose.live-backend-neo4j.yml" ||
	fail "neo4j live-backend compose must still honour NEO4J_PLATFORM"

# ── Image pins match the canonical compose files (no silent drift) ───────
nornicdb_compose="$(probe | rg '^nornicdb_compose=' | cut -d= -f2-)"
neo4j_compose="$(probe | rg '^neo4j_compose=' | cut -d= -f2-)"
nornicdb_pin="$(rg '^    image: ' "${deploy_compose_dir}/${nornicdb_compose}" | head -n 1 | sed 's/^    image: //')"
neo4j_pin="$(rg '^    image: ' "${deploy_compose_dir}/${neo4j_compose}" | head -n 1 | sed 's/^    image: //')"
[[ -n "${nornicdb_pin}" && -n "${neo4j_pin}" ]] || fail "could not read image pins from live-backend compose files"
rg --fixed-strings --quiet -- "${nornicdb_pin}" "${deploy_compose_dir}/docker-compose.yaml" ||
	fail "nornicdb image pin drifted from docker-compose.yaml: ${nornicdb_pin}"
rg --fixed-strings --quiet -- "${neo4j_pin}" "${deploy_compose_dir}/docker-compose.neo4j.yml" ||
	fail "neo4j image pin drifted from docker-compose.neo4j.yml: ${neo4j_pin}"

# ── Targets: one line per CI ledger row, module-relative, named tests ────
mapfile -t lines < <(python3 "${targets}" "${ledger}" "${repo_root}")
[[ "${#lines[@]}" -gt 0 ]] || fail "no CI targets extracted"
for line in "${lines[@]}"; do
	# file|package|tests|backends; the tests field itself contains |
	# separators, so only the head (go/ path) and tail (pinned backends)
	# are asserted here.
	[[ "${line}" == go/* ]] || fail "malformed target line: ${line}"
	case "${line}" in
		*\|nornicdb|*\|neo4j|*\|both) ;;
		*) fail "target line pins no valid backends: ${line}" ;;
	esac
done
ci_rows="$(python3 - "${flat_ledger}" <<'EOF'
import re, sys
print(sum(1 for _, cls in re.findall(r"^  - file: (\S+)\n    tag: .*\n    class: (\S+)\n", open(sys.argv[1]).read(), re.M) if cls == "ci"))
EOF
)"
[[ "${#lines[@]}" == "${ci_rows}" ]] ||
	fail "target count ${#lines[@]} != CI ledger rows ${ci_rows}"

# ── Plan: every CI row schedules on its pinned backends ─────────────────
# (guards the runs-loop field split: the tests field holds |-joined
# names, so a left-anchored split silently dropped multi-Test files)
# (#7324: +1 neo4j ledger row for repository_path_conflict_split_live_test.go)
# (#7245: +2 neo4j ledger rows for infra/fulltext/differential_live_test.go and readiness_live_test.go)
# (#8283: +1 row on both backends for edge/writer/deployable_unit_verify_live_test.go)
# (#6694: +1 neo4j ledger row for tfstate_state_match_edge_retract_delta_live_test.go promoted to CI class)
# (#8168: +2 neo4j ledger rows for module_import_key_live_test.go and module_concurrency_live_test.go)
# (#5385: +1 per backend for newly-classified regeneration_live_test.go, now
# running on both backends)
# (#5385: +1 per backend for the new catalog_sibling_live_test.go sibling
# read proof, running on both backends)
# (#8517: +1 neo4j for the new delete_effectiveness_live_test.go retract
# proof, neo4j-only since relationship DELETE is inert on NornicDB)
# (#751: +1 neo4j for the historical AppSync key read-route proof, which
# requires Neo4j's supported graph semantics)
# (#8795: +4 neo4j ledger rows for the legacy workload detection, retirement,
# and story-route live proofs; #8795 is tested on Neo4j only by owner direction)
# (#8816: +2 neo4j ledger rows for edge/writer runtime_declaration_live_test.go
# and runtime_declaration_retract_live_test.go; Neo4j is the supported backend)
# (#8817: +1 neo4j ledger row for query/runtime/declaration live_correctness_test.go,
# the CI-class list-route proof; Neo4j-only like the #8816 rows)
# (#10110: +1 neo4j ledger row for cmd/reducer semantic_canonical_owner_live_test.go,
# the canonical-ownership regression; Neo4j-only by ledger pin)
# (#10411: +1 neo4j ledger row for storage/cypher/edge/writer/advisory_group_live_test.go,
# the writer reconcile proof; Neo4j-only by ledger pin)
# (#11161: +1 neo4j ledger row for storage/cypher/edge/writer/advisory_group_backend_live_test.go,
# the FOREACH-free reconcile proof; Neo4j-only by ledger pin)
# (#12219: +1 neo4j ledger row for offlinetier/delta_tier_reducer_tfstate_cloud_edge_retract_live_test.go,
# the APPLIED_AS retract proof; Neo4j-only matching canonical graph backend support)
# (#12220: +1 neo4j ledger row for storage/cypher/tfstate_tracks_state_edge_retract_delta_live_test.go,
# the TRACKS_STATE retract proof; Neo4j-only matching canonical graph backend support)
# (#12224: +1 neo4j ledger row for storage/cypher/cloud/dns/writer_live_test.go,
# the DNSRecord + IN_ZONE + ROUTES_TO + PROFILE retract proof; Neo4j-only matching canonical graph backend support)
# (#12315: +1 neo4j ledger row for query/entity/resolve_cloud_resource_live_test.go,
# the CloudResource prefix bounds PROFILE and UID prefix resolution proof; Neo4j-only matching canonical graph backend support)
# (#12305: +2 neo4j ledger rows for storage/cypher/cloud/aws/exposure/indirect_writer_live_test.go
# and storage/cypher/cloud/aws/iam/broad/wildcard_scope_writer_live_test.go,
# the EXPOSED_VIA + CAN_PERFORM_BROAD retract proofs; Neo4j-only matching canonical graph backend support)
# (#12307: +1 neo4j ledger row for storage/cypher/cloud/tfstate/cross_stack_edge_writer_live_test.go,
# the APPLIED_FROM_MODULE + READS_REMOTE_STATE + READS_CLOUD_RESOURCE + TAG_CORRELATED_WITH retract proof; Neo4j-only matching canonical graph backend support)
# (#12305: +1 neo4j ledger row for storage/cypher/cloud/aws/security/lateral/writer_live_test.go,
# the CAN_REACH_LATERALLY projection/non-fabrication/retract proof; Neo4j-only matching canonical graph backend support)
# (#12305-1D: +1 neo4j ledger row for storage/cypher/cloud/aws/logs/unified_writer_live_test.go,
# the UnifiedLogsToWriter Phase 2 LOGS_TO retry/non-fabrication/retract proof preserving Phase 1 edges; Neo4j-only)
# (#12303: +1 neo4j ledger row for storage/cypher/cloudflare/writer_live_test.go,
# the Cloudflare FRONTED_BY/ROUTES_TO + PROFILE retract proof; Neo4j-only matching canonical graph backend support)
# (#12306: +1 neo4j ledger row for storage/cypher/cloud/aws/security/toxic/writer_live_test.go,
# the ToxicCombinationWriter ReadHostRiskSignals/write/retract proof; Neo4j-only matching canonical graph backend support)
# (#12405: +1 neo4j ledger row for storage/cypher/cloud/security/finding/writer_live_test.go,
# the CloudSecurityFinding coalesce and Mode A/B AFFECTS edge retract proof; Neo4j-only matching canonical graph backend support)
# (#12231: +1 neo4j ledger row for storage/cypher/kubernetes/topology/writer_live_test.go,
# the live Kubernetes topology write/retract + PROFILE proof; Neo4j-only matching canonical graph backend support)
# (#12232: +2 neo4j ledger rows for query/kubernetes/reader_profile_live_test.go and
# query/kubernetes/reader_grant_live_test.go, the live Kubernetes topology PROFILE and
# Cypher-level grant/binding proof; Neo4j-only matching canonical graph backend support)
# (#12416: +1 neo4j ledger row for internal/query/security/findings_pagination_profile_live_test.go,
# the live Neo4j PROFILE and <250ms budget proof for truncated-path pagination counts)
# (#12417: +1 neo4j ledger row for internal/query/security/summary_cve_profile_live_test.go,
# the live Neo4j PROFILE and latency/budget proof for findings/summary and cve correlation)
# (#12427: +1 neo4j ledger row for storage/cypher/cloud/resource/node_writer_scope_id_live_test.go,
# the live Neo4j CloudResource scope_id stamp and blank-replay preservation proof)
# (#12418: +1 neo4j ledger row for internal/query/security/posture_remediation_profile_live_test.go,
# the live Neo4j PROFILE and <500ms budget proof for posture, top remediation, and deployed-infra security enrichment)
# (#12236: +1 neo4j ledger row for storage/cypher/edge/writer/observability_topology_live_test.go,
# the seeded Neo4j ambiguous/unique bridge, replay, delta, and sweep proof; Neo4j-only)
# (#12460: +1 neo4j ledger row for internal/query/codeowners/ownership_scale_live_test.go,
# the live Neo4j 1,000-repo/15.6k-edge scaled-perf and PROFILE proof; Neo4j-only)
# (#12463: +1 neo4j ledger row for internal/query/ownership/resolve_scale_live_test.go,
# the live Neo4j 520-repo / 100-item batch ownership resolution scaled-perf and PROFILE proof; Neo4j-only)
# (#12456: +1 neo4j ledger row for internal/storage/cypher/cloud/aws/exposure/cross_writer_synthesis_live_test.go,
# the live Neo4j EC2 direct + indirect cross-writer exposure_tier/open_internet_ports synthesis proof; Neo4j-only)
# (#12493: +1 neo4j ledger row for internal/query/security/wave2_profile_live_test.go,
# the live Neo4j PROFILE and correctness proof for remediation/resources, network/security-groups, edge/cloudflare, and account_names; Neo4j-only)
# (#12550: +1 neo4j ledger row for internal/query/security/compute/posture/ecr_runtime_reader_live_test.go,
# the live Neo4j PROFILE and semantic proof for GraphECRRuntimeReferenceReader; Neo4j-only)
# (#12644: +1 neo4j ledger row for internal/query/impact/gitops_crossplane_live_test.go,
# the live Neo4j PROFILE and GitOps/Crossplane blast-radius + change-surface proof; Neo4j-only)
# (#12258: +2 neo4j ledger rows for storage/cypher/edge/writer/supplychain/writer_live_test.go and
# storage/cypher/edge/writer/advisory_group_impact_live_test.go, the live Neo4j supply-chain graph
# write/retract/replay and AdvisoryGroup DETACH DELETE safety proofs; Neo4j-only)
# (#12259: +1 neo4j ledger row for internal/query/impact/reverse/supply_chain_live_test.go,
# the live Neo4j reverse supply-chain trace tenant isolation and non-starvation proof; Neo4j-only)
# (#12260: +1 neo4j ledger row for storage/cypher/edge/writer/supplychain/writer_anchor_live_test.go,
# the live Neo4j ContainerImageIndex, repo-scoped workload, and canonical alert repository anchor proofs; Neo4j-only)
# (#12769: +1 neo4j ledger row for storage/cypher/edge/writer/supplychain/writer_live_generation_fence_test.go,
# the live Neo4j generation-aware fencing and WriteStats.FenceRejected proofs; Neo4j-only)
# (#12263: +5 neo4j ledger rows for bootstrap-data-plane repository normalized_remote_url backfill,
# document/workitem graph bridge writers, and workitem incident tracking race proofs; Neo4j-only)
# (#12857: +1 neo4j ledger row for incident-finding TRIGGERED_BY_FINDING live Neo4j proof; Neo4j-only)
# (#12878: +1 neo4j ledger row for internal/query/ownership/resolve_ec2_scale_live_test.go,
# the live Neo4j 100-EC2-instance LaunchTemplate/ASG ownership inheritance scaled-perf and PROFILE proof; Neo4j-only)
# (#12360: +1 neo4j ledger row for internal/query/resource_types_neo4j_live_test.go,
# the live Neo4j cloud resource-types PROFILE LIMIT and catalog merge proof; Neo4j-only)
# (#12770: +2 neo4j ledger rows for internal/reducer/maintenance/scoperetire/runner_neo4j_live_test.go and
# internal/storage/cypher/scope_retirement_retract_live_test.go, the live Neo4j standalone scope retirement proofs; Neo4j-only)
# (#12362: +1 neo4j ledger row for internal/query/security/sg_rules_live_test.go,
# the live Neo4j security-group rules PROFILE and redaction proof; Neo4j-only)
# (#12361: +1 neo4j ledger row for internal/query/resource_relationships_neo4j_live_test.go,
# the live Neo4j PROFILE and HTTP proof for cloud resource relationships traversal and cloud relationship verbs; Neo4j-only)
# (#13078: +1 neo4j ledger row for internal/storage/cypher/cloud/security/finding/delegated_admin_live_test.go,
# the live Neo4j contention and before/after scaled PROFILE proof for contributing-scope finding retraction; Neo4j-only)
# (#10822: +1 neo4j ledger row for cmd/reducer/repository_retirement_graph_live_test.go,
# the live Neo4j proof for staged repository retirement graph retraction and 2z residue census; Neo4j-only)
mapfile -t plan < <(ESHU_LIVE_RUNNER_SELFTEST=plan bash "${script}" --backend both)
[[ "${#plan[@]}" == "137" ]] || fail "planned runs ${#plan[@]}, want 137 (34 nornicdb + 103 neo4j)"
mapfile -t plan_nornicdb < <(ESHU_LIVE_RUNNER_SELFTEST=plan bash "${script}" --backend nornicdb)
[[ "${#plan_nornicdb[@]}" == "34" ]] || fail "nornicdb planned runs ${#plan_nornicdb[@]}, want 34"
mapfile -t plan_neo4j < <(ESHU_LIVE_RUNNER_SELFTEST=plan bash "${script}" --backend neo4j)
[[ "${#plan_neo4j[@]}" == "103" ]] || fail "neo4j planned runs ${#plan_neo4j[@]}, want 103"
printf '%s\n' "${plan_neo4j[@]}" | rg -q '^neo4j\|[^|]*\|.*repository_context_workload_count_neo4j_live_test' ||
	fail "materialized workload-count regression missing from neo4j plan"
assert_workload_count_neo4j_only() {
	! printf '%s\n' "$1" | rg -q '^nornicdb\|[^|]*\|.*repository_context_workload_count_neo4j_live_test'
}
printf -v nornicdb_plan_text '%s\n' "${plan_nornicdb[@]}"
assert_workload_count_neo4j_only "${nornicdb_plan_text}" ||
	fail "neo4j-only materialized workload-count regression scheduled on nornicdb"
# Seed a misclassified ledger in a private mirror and prove the pin guard fails.
seed_root="${seed_dir}/misclassified"
mkdir -p "${seed_root}/scripts" "${seed_root}/specs"
cp "${script}" "${seed_root}/scripts/run-live-backend-tests.sh"
ln -s "${repo_root}/scripts/lib" "${seed_root}/scripts/lib"
ln -s "${repo_root}/go" "${seed_root}/go"
awk '
	/^  - file:/ { target = ($0 == "  - file: go/internal/query/repository_context_workload_count_neo4j_live_test.go") }
	target && /^    backends: neo4j$/ { print "    backends: both"; found = 1; next }
	{ print }
	END { if (!found) exit 1 }
' "${flat_ledger}" >"${seed_root}/specs/live-tests.v1.yaml" || fail "could not seed workload-count backend drift"
seeded_plan="$(ESHU_LIVE_RUNNER_SELFTEST=plan bash "${seed_root}/scripts/run-live-backend-tests.sh" --backend nornicdb)" ||
	fail "could not plan misclassified workload-count row"
assert_workload_count_neo4j_only "${seeded_plan}" &&
	fail "misclassified workload-count row passed the neo4j-only guard"
printf '%s\n' "${plan_neo4j[@]}" | rg -q '^neo4j\|[^|]*\|.*ownership_neo4j_live_test' ||
	fail "directory ownership regression missing from neo4j plan"
printf '%s\n' "${plan_nornicdb[@]}" | rg -q '^nornicdb\|[^|]*\|.*ownership_neo4j_live_test' &&
	fail "neo4j-only directory ownership regression scheduled on nornicdb"
printf '%s\n' "${plan_neo4j[@]}" | rg -q '^neo4j\|[^|]*\|.*trace_deployment_oci_bound_live_test' ||
	fail "OCI registry-truth row-limit proof (#6590) missing from neo4j plan"
printf '%s\n' "${plan_nornicdb[@]}" | rg -q '^nornicdb\|[^|]*\|.*trace_deployment_oci_bound_live_test' &&
	fail "neo4j-only OCI registry-truth row-limit proof (#6590) scheduled on nornicdb"
for backend in nornicdb neo4j; do
	printf '%s\n' "${plan[@]}" | rg -q "^${backend}\\|[^|]*\\|.*context_uid_anchor_live_test" ||
		fail "entity-context uid anchor regression missing from ${backend} plan"
done
for multi in scoped_grant_live_test scoped_selector_live_test; do
	printf '%s\n' "${plan[@]}" | rg -q "^nornicdb\\|[^|]*\\|.*${multi}" || fail "${multi} missing from nornicdb plan"
	printf '%s\n' "${plan[@]}" | rg -q "^neo4j\\|[^|]*\\|.*${multi}" || fail "${multi} missing from neo4j plan"
done
for pinned in complexity_list_answer_truth nornicdb_incoming_anchor; do
	printf '%s\n' "${plan[@]}" | rg -q "^neo4j\\|[^|]*\\|.*${pinned}" &&
		fail "${pinned} scheduled on neo4j despite nornicdb pin"
done

# Shards must partition the real ledger plan, including every multi-Test field.
shard_plan="${seed_dir}/shards.plan"
: >"${shard_plan}"
for shard in 1/4 2/4 3/4 4/4; do
    ESHU_LIVE_RUNNER_SELFTEST=plan bash "${script}" --shard "${shard}" >>"${shard_plan}"
done
printf '%s\n' "${plan[@]}" | sort >"${seed_dir}/full.plan"
sort "${shard_plan}" >"${seed_dir}/shards.sorted"
cmp "${seed_dir}/full.plan" "${seed_dir}/shards.sorted" || fail "shards lose or duplicate ledger coverage"
probe --shard 0/4 >/dev/null 2>&1 && fail "invalid shard passed"
probe --shard 1/3 >/dev/null 2>&1 && fail "unsupported shard count passed"
probe --shard 1/4 --no-compose --results "${seed_dir}/unsafe.json" >/dev/null 2>&1 &&
    fail "ambient backend run can emit a CI coverage result"

printf 'test-run-live-backend-tests: static probes passed (%s targets, %s planned runs)\n' "${#lines[@]}" "${#plan[@]}"
