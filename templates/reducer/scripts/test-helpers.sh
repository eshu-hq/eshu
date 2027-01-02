#!/usr/bin/env bash
# Tests pin-digest.sh and run-conformance.sh with fake docker and go binaries,
# so it needs no registry, no image, and no Go build.
# Run: bash scripts/test-helpers.sh
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
fail=0
pass() { echo "PASS $1"; }
bad() { echo "FAIL $1"; fail=1; }

mkdir -p "${work}/bin"
digest="ghcr.io/example/reducer@sha256:$(printf 'ab%.0s' {1..32})"
cat >"${work}/bin/docker" <<EOF
#!/usr/bin/env bash
[ "\$1" = inspect ] && echo "${digest}" && exit 0
exit 2
EOF
cat >"${work}/bin/go" <<'EOF'
#!/usr/bin/env bash
echo "go $*" >>"${FAKE_GO_LOG}"
[ "${FAKE_GO_FAIL:-}" = "$1" ] && exit 1
exit 0
EOF
chmod +x "${work}/bin/docker" "${work}/bin/go"
export PATH="${work}/bin:${PATH}"

if out="$(bash "${here}/pin-digest.sh" ghcr.io/example/reducer:v1)" &&
	[[ "${out}" == *"image: ${digest}"* ]]; then
	pass "pin-digest prints the pinned image line"
else
	bad "pin-digest prints the pinned image line"
fi
if bash "${here}/pin-digest.sh" >/dev/null 2>&1; then
	bad "pin-digest without a ref fails"
else
	pass "pin-digest without a ref fails"
fi

export FAKE_GO_LOG="${work}/go.log"
if bash "${here}/run-conformance.sh" >/dev/null &&
	[ "$(cat "${FAKE_GO_LOG}")" = "$(printf 'go mod tidy -diff\ngo build ./...\ngo vet ./...\ngo test -race ./... -count=1')" ]; then
	pass "run-conformance runs tidy, build, vet, and race tests in order"
else
	bad "run-conformance runs tidy, build, vet, and race tests in order"
fi
: >"${FAKE_GO_LOG}"
if FAKE_GO_FAIL=vet bash "${here}/run-conformance.sh" >/dev/null 2>&1; then
	bad "run-conformance stops on a failing step"
elif [[ "$(cat "${FAKE_GO_LOG}")" == *"go test"* ]]; then
	bad "run-conformance stops on a failing step (tests ran after vet failed)"
else
	pass "run-conformance stops on a failing step"
fi

exit "${fail}"
