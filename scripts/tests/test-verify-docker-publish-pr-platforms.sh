#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

workflow="${1:-.github/workflows/docker-publish.yml}"
pr_workflow="${2:-.github/workflows/docker-publish-pr.yml}"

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
# The PR build path runs in its own read-only reusable workflow
# (.github/workflows/docker-publish-pr.yml, #12576) with zero write scopes,
# while docker-publish.yml keeps the push/sign step fences as defense-in-depth.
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
push_fence_jq="${ROOT}/scripts/lib/common/docker-publish-push-fence.jq"
push_violations="$(jq -rs -f "${push_fence_jq}" <<<"$jobs_json")" || {
	printf 'docker publish push fences cannot be evaluated\n' >&2
	exit 1
}
if [[ -n "${push_violations}" ]]; then
	printf 'FAIL: docker publish workflow must not push from pull_request: %s\n' \
		"${push_violations//$'\n'/; }" >&2
	exit 1
fi
[[ -r "${pr_workflow}" ]] || {
	printf 'FAIL: read-only PR docker workflow is missing: %s\n' "${pr_workflow}" >&2
	exit 1
}
pr_platforms="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "env") | .value | select(tag == "!!map") | to_entries | .[] | select(.key == "IMAGE_PLATFORMS") | .value]' "$pr_workflow" | jq -c .)" || {
	printf 'PR docker workflow env.IMAGE_PLATFORMS cannot be parsed\n' >&2
	exit 1
}
if [[ "${pr_platforms}" != '["linux/amd64"]' ]]; then
	printf 'PR docker workflow must pin IMAGE_PLATFORMS to exact "linux/amd64", got %s\n' "${pr_platforms}" >&2
	exit 1
fi
pr_jobs_json="$(yq -o=json -I=0 'explode(.) | .jobs' "$pr_workflow")" || {
	printf 'PR docker workflow jobs cannot be parsed\n' >&2
	exit 1
}
pr_readonly_jq="${ROOT}/scripts/lib/common/docker-publish-pr-readonly.jq"
pr_violations="$(jq -rs -f "${pr_readonly_jq}" <<<"$pr_jobs_json")" || {
	printf 'PR docker workflow read-only check cannot be evaluated\n' >&2
	exit 1
}
if [[ -n "${pr_violations}" ]]; then
	printf 'FAIL: PR docker workflow must remain build-only and read-only: %s\n' \
		"${pr_violations//$'\n'/; }" >&2
	exit 1
fi
if rg -n -- "merge_group" "$workflow" "$pr_workflow" >&2; then
	printf '%s\n' 'docker publish workflows still reference the removed merge_group event (lines above)' >&2
	exit 1
fi

require_workflow_pattern \
	'platforms: ${{ env.IMAGE_PLATFORMS }}' \
	'docker publish build step must use IMAGE_PLATFORMS'

require_workflow_pattern \
	'uses: sigstore/cosign-installer@881c63bd87e38389154debd8331404ce7ca8a3ab # v4.1.4' \
	'docker publish workflow must install cosign for image signing and verification'

require_workflow_pattern \
	'cosign sign --yes "${IMAGE_REF}"' \
	'docker publish workflow must keylessly sign pushed image digests'

require_workflow_pattern \
	'cosign verify "${IMAGE_REF}" \' \
	'docker publish workflow must verify pushed image signatures in CI'

require_workflow_pattern \
	'uses: anchore/sbom-action@e22c389904149dbc22b58101806040fa8d37a610 # v0.24.0' \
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
	'uses: actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2' \
	'docker publish workflow must download the generated SBOM artifact before release upload'

require_workflow_pattern \
	'run: bash scripts/ci/release-publish.sh dist/eshu-image-sbom.spdx.json' \
	'docker publish workflow must attach the SBOM and publish through release-publish.sh'

require_workflow_pattern \
	'group: release-publish-${{ github.ref_name }}' \
	'docker publish workflow must serialize release publication per tag'

# Draft-then-publish under GitHub Immutable Releases (eshu#12715). Behavior is
# covered by scripts/tests/test-release-draft-publish.py; these pin who may publish.
require_release_pattern() {
	local file="$1" pattern="$2" message="$3"
	if ! rg -F -q -- "$pattern" "$file"; then
		printf '%s\n' "$message" >&2
		exit 1
	fi
}
require_release_pattern .github/workflows/build.yml \
	'run: bash scripts/ci/release-stage-draft.sh release-assets' \
	'build workflow must stage the release through release-stage-draft.sh'
require_release_pattern scripts/ci/release-stage-draft.sh \
	'create_flags=(--draft --verify-tag ' \
	'release staging must create a draft for an existing tag'
build_assets="$(awk '/^RELEASE_BUILD_ASSETS=\($/{f=1;next} f&&/^\)$/{exit} f{printf "%s ",$1}' \
	scripts/ci/release-lib.sh)"
if [[ "${build_assets}" != 'eshu-admin-linux-x86_64 eshu-admin-linux-arm64 eshu-admin-macos-arm64 eshu-admin-macos-x86_64 SHA256SUMS ' ]]; then
	printf 'release build asset list differs from the pinned five: %s\n' "${build_assets}" >&2
	exit 1
fi
require_release_pattern scripts/ci/release-lib.sh \
	'RELEASE_SBOM_ASSET=eshu-image-sbom.spdx.json' \
	'release asset list must include the image SBOM'
require_release_pattern scripts/ci/release-publish.sh \
	'release_is_complete "${draft}" ||' \
	'release publisher must require the exact six assets before publishing'
require_release_pattern scripts/ci/release-publish.sh \
	'sha256sum --strict -c SHA256SUMS' \
	'release publisher must verify checksums with sha256sum -c before publishing'
require_release_pattern scripts/ci/release-publish.sh \
	'-F draft=false' \
	'release publisher must publish the draft'
if rg -q 'draft[=:] ?false|gh release upload|action-gh-release' \
	.github/workflows/build.yml scripts/ci/release-lib.sh scripts/ci/release-stage-draft.sh; then
	printf '%s\n' 'only the docker publish release script may publish a release' >&2
	exit 1
fi

require_workflow_pattern \
	"needs.changes.outputs.image == 'true' && needs.build-and-push-image.result == 'success' && github.ref_type == 'tag'" \
	'docker publish workflow must restrict release SBOM asset publishing to successful image tag releases'

require_workflow_pattern \
	'uses: actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6 # v4.2.2' \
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
	# Pass multiline YAML via ENVIRON rather than awk -v so POSIX/BSD awk
	# does not reject physical newlines (#13638).
	seed_push() {
		ESHU_REPL="$1" awk '/^          push: / && !done { print ENVIRON["ESHU_REPL"]; done = 1; next } { print }' \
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

	# Push-capable steps added to a non-exempt job.
	seed_step() {
		ESHU_STEP="$1" awk '/^  [A-Za-z][A-Za-z0-9_-]*:$/ { job = $0 } { print }
			job == "  verify-reproducibility:" && /^    steps:$/ { print ENVIRON["ESHU_STEP"] }' \
			"$workflow" >"${scratch}/seed.yml"
	}
	step_guard='without the exact no-PR fence'
	seed_step $'      - uses: docker/login-action@v4\n        with:\n          password: ${{ secrets.GITHUB_TOKEN }}'
	expect_violation "${scratch}/seed.yml" "${step_guard}" 'unfenced registry login'
	for cmd in 'docker push ghcr.io/x/y' 'docker buildx build --push .' \
		'cosign sign --yes x' 'oras push ghcr.io/x/y f' \
		'docker buildx build --output type=registry .' \
		$'|\n          "${CRANE_BIN}" copy a b' \
		$'|\n          docker buildx build \\\n            --push .'; do
		seed_step "      - run: ${cmd}"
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

	# Read-only PR workflow seeded RED cases (#12576).
	expect_pr_violation() {
		local file="$1" reason="$2" label="$3" out
		if cmp -s "$pr_workflow" "$file"; then
			printf 'seeded PR %s changed nothing\n' "$label" >&2
			exit 1
		fi
		if out="$(bash "$0" "$workflow" "$file" 2>&1)"; then
			printf 'seeded PR %s was not detected\n' "$label" >&2
			exit 1
		fi
		case "${out}" in
			*"${reason}"*) ;;
			*)
				printf "seeded PR %s did not fail with '%s': %s\n" "$label" "$reason" "$out" >&2
				exit 1
				;;
		esac
	}
	sed 's/^  IMAGE_PLATFORMS: linux\/amd64$/  IMAGE_PLATFORMS: linux\/amd64,linux\/arm64/' \
		"$pr_workflow" >"${scratch}/pr-seed.yml"
	expect_pr_violation "${scratch}/pr-seed.yml" 'must pin IMAGE_PLATFORMS to exact "linux/amd64"' 'dual-arch IMAGE_PLATFORMS'
	awk '/^          push: false$/ && !done { print "          push: true"; done = 1; next } { print }' \
		"$pr_workflow" >"${scratch}/pr-seed.yml"
	expect_pr_violation "${scratch}/pr-seed.yml" 'PR build push input must be false' 'push: true'
	awk '/^          push: false$/ && !done { print; print "          cache-to: type=registry,ref=ghcr.io/eshu-hq/eshu-buildcache:runtime,mode=max"; done = 1; next } { print }' \
		"$pr_workflow" >"${scratch}/pr-seed.yml"
	expect_pr_violation "${scratch}/pr-seed.yml" 'PR build must not export cache-to' 'cache-to'
	awk '/^          push: false$/ && !done { print; print "          secrets: token=${{ secrets.GITHUB_TOKEN }}"; done = 1; next } { print }' \
		"$pr_workflow" >"${scratch}/pr-seed.yml"
	expect_pr_violation "${scratch}/pr-seed.yml" 'PR build must not pass secrets' 'secrets input'
	awk '/^  build-image:$/ { print; print "    container:\n      image: alpine\n      credentials:\n        password: ${{ secrets.GITHUB_TOKEN }}"; next } { print }' \
		"$pr_workflow" >"${scratch}/pr-seed.yml"
	expect_pr_violation "${scratch}/pr-seed.yml" 'container.credentials is forbidden' 'container.credentials'
fi

printf 'docker publish release integrity guards passed\n'
