#!/usr/bin/env bash
#
# Regression test for scripts/package_terraform_schemas.sh lockfile version
# extraction and gzip packaging.

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
script_src="${repo_root}/scripts/package_terraform_schemas.sh"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT

mkdir -p \
  "${tmp_root}/scripts" \
  "${tmp_root}/schemas" \
  "${tmp_root}/terraform_providers/aws" \
  "${tmp_root}/go/internal/terraformschema/schemas"

cp "${script_src}" "${tmp_root}/scripts/package_terraform_schemas.sh"
chmod +x "${tmp_root}/scripts/package_terraform_schemas.sh"

cat >"${tmp_root}/schemas/aws.json" <<'EOF'
{"format_version":"1.0","provider_schemas":{"registry.terraform.io/hashicorp/aws":{"resource_schemas":{}}}}
EOF

cat >"${tmp_root}/terraform_providers/aws/.terraform.lock.hcl" <<'EOF'
# This file is maintained automatically by "terraform init".

provider "registry.terraform.io/hashicorp/aws" {
  version     = "5.100.0"
  constraints = "~> 5.0"
  hashes = [
    "h1:example",
  ]
}
EOF

"${tmp_root}/scripts/package_terraform_schemas.sh" aws

expected="${tmp_root}/go/internal/terraformschema/schemas/aws-5.100.0.json.gz"
if [[ ! -f "${expected}" ]]; then
  printf 'FAIL: expected packaged schema %s, found:\n' "${expected}" >&2
  ls -la "${tmp_root}/go/internal/terraformschema/schemas" >&2
  exit 1
fi

gzip -t "${expected}"

# Negative case: lockfile without a version line must fail closed instead of
# packaging an empty-version artifact.
rm -f "${expected}"
cat >"${tmp_root}/terraform_providers/aws/.terraform.lock.hcl" <<'EOF'
# Missing version attribute intentionally.
provider "registry.terraform.io/hashicorp/aws" {
  constraints = "~> 5.0"
}
EOF

err_out="$("${tmp_root}/scripts/package_terraform_schemas.sh" aws 2>&1 || true)"
if "${tmp_root}/scripts/package_terraform_schemas.sh" aws >/dev/null 2>&1; then
  printf 'FAIL: package_terraform_schemas.sh accepted a lockfile without a version\n' >&2
  exit 1
fi
if [[ "${err_out}" != *"Could not extract provider version"* ]]; then
  printf 'FAIL: expected empty-version error message, got:\n%s\n' "${err_out}" >&2
  exit 1
fi
if [[ -f "${tmp_root}/go/internal/terraformschema/schemas/aws-.json.gz" ]]; then
  printf 'FAIL: empty-version artifact aws-.json.gz should not have been written\n' >&2
  exit 1
fi

printf 'PASS: scripts/package_terraform_schemas.sh extracted version 5.100.0 and failed closed on missing version\n'
