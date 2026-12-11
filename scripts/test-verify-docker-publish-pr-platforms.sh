#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

workflow="${1:-.github/workflows/docker-publish.yml}"

require_workflow_pattern() {
	local pattern="$1"
	local message="$2"

	if ! rg -F -q -- "$pattern" "$workflow"; then
		printf '%s\n' "$message" >&2
		exit 1
	fi
}

require_workflow_pattern \
	"IMAGE_PLATFORMS: \${{ github.event_name == 'pull_request' && 'linux/amd64' || (github.event_name == 'workflow_dispatch' && (inputs.platforms || 'linux/amd64') || 'linux/amd64,linux/arm64') }}" \
	'docker publish workflow must limit pull_request builds to linux/amd64, default workflow_dispatch to linux/amd64, and keep tag releases dual-arch'

require_workflow_pattern \
	"      - 'v*'" \
	'docker publish workflow must preserve v* tag release builds'

if awk '/^  push:/{in_push=1; next} in_push && /^  [a-z_]+:/{exit} in_push{print}' "$workflow" | rg -q 'branches:'; then
	printf '%s\n' 'docker publish workflow must not build images on every push to main' >&2
	exit 1
fi

# No merge_group trigger remains (merge queue off, #8288): publication guards
# exclude pull_request only, and no guard may name the removed event.
# Drift guard, not a security boundary (#12499): a known push or sign step
# that loses its no-PR fence fails here. A pull_request run executes the PR's
# own workflow files, so a PR can edit this gate away; the follow-up for the
# permission partition is eshu-hq/eshu#12576. Checked on the parsed steps, so
# quoted keys, flow maps and aliases read the same as block style.
#   1. Every docker/build-push-action step (at least one): exactly one push
#      input (input names are case-insensitive) equal to the no-PR fence, no
#      outputs input, and cache-to only in the push-event-only form.
#   2. In every job that can run on pull_request, a step without the exact
#      no-PR if: may only use an allowlisted action and may not run a command
#      that pushes or signs. The run: check is a list of known literal
#      spellings; a script, a variable-indirected command, or a credential
#      passed through a container or services block is not seen.
# The jobs exempt from rule 2 have job conditions that exclude pull_request,
# pinned by scripts/dev/test-docker-publish-ci-mirror-mode.sh. A new job name
# is not exempt.
for tool in yq jq; do
	command -v "${tool}" >/dev/null || {
		printf 'required tool not found: %s\n' "${tool}" >&2
		exit 1
	}
done
jobs_json="$(yq -o=json -I=0 'explode(.) | .jobs' "$workflow")" || {
	printf 'docker publish workflow jobs cannot be parsed\n' >&2
	exit 1
}
# A quoted heredoc, so the jq program's own quotes need no shell escaping.
read -r -d '' push_fence_jq <<'JQ' || true
  def action: (.uses // "") | tostring | (split("@")[0] // "") | ascii_downcase;
  def inputs($name): [(.with // {}) | to_entries[] | select(.key | ascii_downcase == $name) | .value];
  def cache_ok: type == "string" and test(
    "^\\$\\{\\{ github\\.event_name == 'push' && ('type=registry,[^']*'|format\\('type=registry,[^']*', matrix\\.component\\)) \\|\\| '' \\}\\}$");
  [ .[] | to_entries[] | .key as $job | (.value.steps // [])[] | . + {job: $job} ] as $steps
  | [ $steps[] | select(action == "docker/build-push-action") ] as $builds
  | (if ($builds | length) == 0 then "no docker/build-push-action step found" else empty end),
    ($builds[]
      | "\(.job) / \(.name // .uses)" as $at
      | (if inputs("push") != ["${{ github.event_name != 'pull_request' }}"]
         then "\($at): push input is not the no-PR fence" else empty end),
        (if inputs("outputs") != [] then "\($at): outputs input can push" else empty end),
        (if (inputs("cache-to") | all(cache_ok)) then empty
         else "\($at): cache-to is not limited to push events" end)),
    ($steps[]
      | select(.job | IN("promote-moving-tags", "attach-release-sbom",
          "publish-ci-service-mirrors", "verify-public-ci-service-mirrors") | not)
      | select(.if != "${{ github.event_name != 'pull_request' }}")
      | "\(.job) / \(.name // .uses // .run)" as $at
      | (if .uses != null and (action | IN("actions/checkout", "actions/setup-node",
            "docker/setup-buildx-action", "docker/metadata-action",
            "docker/build-push-action") | not)
         then "\($at): action \(action) without the exact no-PR fence" else empty end),
        (if ((.run // "") | gsub("\\\\\n"; " ") | test(
            "docker\\s+([a-z-]+\\s+)?(push|login)\\b|(^|\\s)--push\\b|imagetools\\s+create"
            + "|(--output|--cache-to|\\s-o)(\\s+|=)\\S*(type=registry|push=true)"
            + "|(crane|CRANE_BIN)[\"}]*\\s+(push|copy|cp|tag)\\b"
            + "|cosign\\s+(sign|attest|attach|upload|copy)|oras\\s+(push|attach|cp|copy|tag)\\b"))
         then "\($at): push or sign command without the exact no-PR fence" else empty end))

JQ
push_violations="$(jq -rs "${push_fence_jq}" <<<"$jobs_json")" || {
	printf 'docker publish push fences cannot be evaluated\n' >&2
	exit 1
}
if [[ -n "${push_violations}" ]]; then
	printf 'FAIL: docker publish workflow must not push from pull_request: %s\n' \
		"${push_violations//$'\n'/; }" >&2
	exit 1
fi
if rg -n -- "merge_group" "$workflow" >&2; then
	printf '%s\n' 'docker publish workflow still references the removed merge_group event (lines above)' >&2
	exit 1
fi

require_workflow_pattern \
	'platforms: ${{ env.IMAGE_PLATFORMS }}' \
	'docker publish build step must use IMAGE_PLATFORMS'

require_workflow_pattern \
	'uses: sigstore/cosign-installer@v4.1.0' \
	'docker publish workflow must install cosign for image signing and verification'

require_workflow_pattern \
	'cosign sign --yes "${IMAGE_REF}"' \
	'docker publish workflow must keylessly sign pushed image digests'

require_workflow_pattern \
	'cosign verify "${IMAGE_REF}" \' \
	'docker publish workflow must verify pushed image signatures in CI'

require_workflow_pattern \
	'uses: anchore/sbom-action@v0' \
	'docker publish workflow must generate a Syft SBOM'

require_workflow_pattern \
	'image: ${{ env.REGISTRY }}/${{ env.IMAGE_NAME }}@${{ steps.build.outputs.digest }}' \
	'docker publish workflow must generate the SBOM from the pushed image digest'

require_workflow_pattern \
	'format: spdx-json' \
	'docker publish workflow must produce an SPDX JSON SBOM'

require_workflow_pattern \
	'upload-release-assets: false' \
	'docker publish workflow must keep release asset upload out of the PR-capable build job'

require_workflow_pattern \
	'uses: actions/download-artifact@v4' \
	'docker publish workflow must download the generated SBOM artifact before release upload'

require_workflow_pattern \
	'gh release upload "${GITHUB_REF_NAME}" "dist/eshu-image-sbom.spdx.json" \' \
	'docker publish workflow must attach the generated SBOM to the GitHub Release'

require_workflow_pattern \
	'--clobber' \
	'docker publish workflow must make SBOM release asset upload idempotent'

require_workflow_pattern \
	"needs.changes.outputs.image == 'true' && github.ref_type == 'tag'" \
	'docker publish workflow must restrict release SBOM asset publishing to image tag releases'

require_workflow_pattern \
	'uses: actions/attest@v4' \
	'docker publish workflow must publish an SBOM attestation'

require_workflow_pattern \
	'sbom-path: dist/eshu-image.spdx.json' \
	'docker publish workflow must attest the generated SBOM'

require_workflow_pattern \
	'gh attestation verify "${OCI_IMAGE_REF}" \' \
	'docker publish workflow must verify image attestations in CI'

require_workflow_pattern \
	'--predicate-type https://spdx.dev/Document/v2.3' \
	'docker publish workflow must verify SPDX SBOM attestations in CI'

require_workflow_pattern \
	'actions: read' \
	'docker publish workflow must allow SBOM release asset lookup'

require_workflow_pattern \
	'contents: write' \
	'docker publish workflow must allow tag releases to attach SBOM assets'

if ! rg -F -q 'packages: write' "$workflow" ||
	! rg -F -q 'id-token: write' "$workflow" ||
	! rg -F -q 'attestations: write' "$workflow"; then
	printf 'docker publish workflow must grant package, OIDC, and attestation permissions\n' >&2
	exit 1
fi

if [[ "$#" -eq 0 ]]; then
	scratch="$(mktemp -d)"
	trap 'rm -r -- "${scratch}"' EXIT
	# Each seeded file must fail, and for the stated reason.
	expect_violation() {
		local file="$1" reason="$2" label="$3" out
		if cmp -s "$workflow" "$file"; then
			printf 'seeded %s changed nothing\n' "$label" >&2
			exit 1
		fi
		if out="$(bash "$0" "$file" 2>&1)"; then
			printf 'seeded %s was not detected\n' "$label" >&2
			exit 1
		fi
		case "${out}" in
			*"${reason}"*) ;;
			*)
				printf "seeded %s did not fail with '%s': %s\n" "$label" "$reason" "$out" >&2
				exit 1
				;;
		esac
	}
	# Replace the first build step's push: line with the given line(s).
	seed_push() {
		awk -v repl="$1" '/^          push: / && !done { print repl; done = 1; next } { print }' \
			"$workflow" >"${scratch}/seed.yml"
	}
	fenced="          push: \${{ github.event_name != 'pull_request' }}"
	push_guard='must not push from pull_request'
	for line in '          push: true' '          "push": true' \
		"${fenced}"$'\n''          Push: true' \
		"${fenced}"$'\n''          outputs: type=registry'; do
		seed_push "${line}"
		expect_violation "${scratch}/seed.yml" "${push_guard}" "build input '${line}'"
	done
	# Flow style: the whole with: map of the first build step on one line.
	awk '/uses: docker\/build-push-action/ && !done { print; print "        with: {context: ., push: true}"; skip = 1; done = 1; next }
		skip && /^      - / { skip = 0 }
		!skip { print }' "$workflow" >"${scratch}/seed.yml"
	expect_violation "${scratch}/seed.yml" "${push_guard}" 'flow-style push: true'
	awk '/^          cache-to: / && !done { print "          cache-to: type=registry,ref=ghcr.io/eshu-hq/eshu-buildcache:runtime"; done = 1; next } { print }' \
		"$workflow" >"${scratch}/seed.yml"
	expect_violation "${scratch}/seed.yml" "${push_guard}" 'unfenced cache-to'

	# Push-capable steps added to a pull_request job.
	seed_step() {
		awk -v step="$1" '/^  [A-Za-z][A-Za-z0-9_-]*:$/ { job = $0 } { print }
			job == "  verify-apk-floors:" && /^    steps:$/ { print step }' \
			"$workflow" >"${scratch}/seed.yml"
	}
	step_guard='without the exact no-PR fence'
	seed_step $'      - uses: docker/login-action@v3\n        with:\n          password: ${{ secrets.GITHUB_TOKEN }}'
	expect_violation "${scratch}/seed.yml" "${step_guard}" 'unfenced registry login'
	for cmd in 'docker push ghcr.io/x/y' 'docker buildx build --push .' \
		'cosign sign --yes x' 'oras push ghcr.io/x/y f' \
		'docker buildx build --output type=registry .' \
		$'|\n          "${CRANE_BIN}" copy a b' \
		$'|\n          docker buildx build \\\n            --push .'; do
		seed_step "      - run: ${cmd//\\/\\\\}"
		expect_violation "${scratch}/seed.yml" "${step_guard}" "unfenced run '${cmd}'"
	done
	for name in 'Install cosign' 'Sign Docker image' 'Log in to Container Registry'; do
		awk -v wanted="      - name: ${name}" '$0 == wanted && !done { print; getline; done = 1; next } { print }' \
			"$workflow" >"${scratch}/seed.yml"
		expect_violation "${scratch}/seed.yml" "${step_guard}" "'${name}' without its if:"
	done
	awk '/^      - name: Log in to Container Registry$/ && !done { print; getline; sub(/ }}$/, " || true }}"); done = 1 } { print }' \
		"$workflow" >"${scratch}/seed.yml"
	expect_violation "${scratch}/seed.yml" "${step_guard}" 'weakened login fence'
fi

printf 'docker publish release integrity guards passed\n'
