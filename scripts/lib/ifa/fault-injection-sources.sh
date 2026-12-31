#!/usr/bin/env bash
# Source inventory for scripts/verify/ifa-fault-injection.sh. This is a plain
# library, not an executable: it deliberately does not change the caller's
# shell options. Keeping the inventory here leaves the gate entrypoint focused
# on configuration and the independently mirrored ordered dispatch list.

ifa_fault_sources_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"

# shellcheck source=scripts/lib/ifa/fault-injection-diagnostics.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-diagnostics.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-driver.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-driver.sh"
# shellcheck source=scripts/lib/ifa/fault-shard.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-shard.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-sql-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-sql-cells.sh"
# Self-sources its mechanism files and the family registry.
# shellcheck source=scripts/lib/ifa/fault-generic-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-generic-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-generic-baseline-cell.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-generic-baseline-cell.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-code-call-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-code-call-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-rationale-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-rationale-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-collateral-nodes.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-collateral-nodes.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-delivery-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-delivery-cells.sh"
# shellcheck source=scripts/lib/ifa/sql-delta-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/sql-delta-live.sh"
# shellcheck source=scripts/lib/ifa/code-call-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/code-call-live.sh"
# shellcheck source=scripts/lib/ifa/documentation-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/documentation-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-documentation-ack-barrier.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-documentation-ack-barrier.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-documentation-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-documentation-cells.sh"
# shellcheck source=scripts/lib/ifa/deployable-unit-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/deployable-unit-live.sh"
# shellcheck source=scripts/lib/ifa/deployable-unit-live-diagnostics.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/deployable-unit-live-diagnostics.sh"
# shellcheck source=scripts/lib/ifa/deployable-unit-live-converge.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/deployable-unit-live-converge.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-deployable-unit-lock.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-deployable-unit-lock.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-deployable-unit-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-deployable-unit-cells.sh"
# shellcheck source=scripts/lib/ifa/rationale-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/rationale-live.sh"
# shellcheck source=scripts/lib/ifa/codeowners-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/codeowners-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-codeowners-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-codeowners-cells.sh"
# shellcheck source=scripts/lib/ifa/repo-dependency-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/repo-dependency-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-repo-dependency-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-repo-dependency-cells.sh"
# shellcheck source=scripts/lib/ifa/submodule-pin-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/submodule-pin-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-submodule-pin-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-submodule-pin-cells.sh"
# shellcheck source=scripts/lib/ifa/inheritance-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/inheritance-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-inheritance-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-inheritance-cells.sh"
# shellcheck source=scripts/lib/ifa/shell-exec-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/shell-exec-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-shell-exec-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-shell-exec-cells.sh"
# shellcheck source=scripts/lib/ifa/workload-dependency-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/workload-dependency-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-workload-dependency-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-workload-dependency-cells.sh"
# shellcheck source=scripts/lib/ifa/symbol-runtime-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/symbol-runtime-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-symbol-runtime-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-symbol-runtime-cells.sh"
# Direct-materialization families (#6309): shared drive/assert callbacks plus
# each family's own custom cells.
# shellcheck source=scripts/lib/ifa/direct-family-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-cloud-resource.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-cloud-resource.sh"
# Provenance direct family (#6228 slice C live leaf): split drive/assert lib
# under the tooling line cap, paired with ifa_direct_family_live.sh above.
# shellcheck source=scripts/lib/ifa/direct-family-live-built-from.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-built-from.sh"
# Image direct family (#6228 slice D live leaf): split drive/assert lib under
# the tooling line cap, paired with ifa_direct_family_live.sh above.
# shellcheck source=scripts/lib/ifa/direct-family-live-cloud-resource-container-image.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-cloud-resource-container-image.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-crossplane-satisfied-by.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-crossplane-satisfied-by.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-derived-from.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-derived-from.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-observability-coverage.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-observability-coverage.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-incident-routing-evidence.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-incident-routing-evidence.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-publishes.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-publishes.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-security-group-reachability.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-security-group-reachability.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-s3-external-principal-grant.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-s3-external-principal-grant.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-code-interproc-evidence.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-code-interproc-evidence.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-code-taint-evidence.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-code-taint-evidence.sh"
# shellcheck source=scripts/lib/ifa/direct-family-live-runtime-declaration.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/direct-family-live-runtime-declaration.sh"
# shellcheck source=scripts/lib/ifa/advisory-group-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/advisory-group-live.sh"
# Vault families (#6228 slice A): split drive/assert lib under the tooling line cap.
# shellcheck source=scripts/lib/ifa/vault-family-live.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/vault-family-live.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-kubernetes-namespace-environment-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-kubernetes-namespace-environment-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-iam-instance-profile-role-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-iam-instance-profile-role-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-iam-can-assume-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-iam-can-assume-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-iam-escalation-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-iam-escalation-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-authenticates-vault-role-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-authenticates-vault-role-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-uses-vault-policy-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-uses-vault-policy-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-grants-secret-read-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-grants-secret-read-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-assumes-iam-role-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-assumes-iam-role-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-uses-service-account-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-uses-service-account-cells.sh"
# Trust-chain commit wait for the uses_vault_policy stage function: split
# from the cells file above under the 500-line cap.
# shellcheck source=scripts/lib/ifa/fault-injection-uses-vault-policy-trust-chain.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-uses-vault-policy-trust-chain.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-grants-secret-read-trust-chain.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-grants-secret-read-trust-chain.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-semantic-entity-containment-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-semantic-entity-containment-cells.sh"
# Trust-chain commit wait for the assumes_iam_role stage function: split
# from the cells file above under the 500-line cap.
# shellcheck source=scripts/lib/ifa/fault-injection-assumes-iam-role-trust-chain.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-assumes-iam-role-trust-chain.sh"
# Trust-chain commit wait for the uses_service_account stage function: split
# from the cells file above under the 500-line cap.
# shellcheck source=scripts/lib/ifa/fault-injection-uses-service-account-trust-chain.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-uses-service-account-trust-chain.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-iam-can-perform-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-iam-can-perform-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-ec2-uses-profile-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-ec2-uses-profile-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-s3-logs-to-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-s3-logs-to-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-built-from-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-built-from-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-cloud-resource-container-image-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-cloud-resource-container-image-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-crossplane-satisfied-by-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-crossplane-satisfied-by-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-derived-from-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-derived-from-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-observability-coverage-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-observability-coverage-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-incident-routing-evidence-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-incident-routing-evidence-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-publishes-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-publishes-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-security-group-sg-rule-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-security-group-sg-rule-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-security-group-rule-endpoint-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-security-group-rule-endpoint-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-s3-external-principal-grant-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-s3-external-principal-grant-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-code-interproc-evidence-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-code-interproc-evidence-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-code-taint-evidence-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-code-taint-evidence-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-runtime-declaration-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-runtime-declaration-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-advisory-group-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-advisory-group-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-impact-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-impact-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-cloud-resource-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-cloud-resource-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-kubernetes-correlation-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-kubernetes-correlation-cells.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-workload-cloud-relationship-cells.sh
source "${ifa_fault_sources_root}/scripts/lib/ifa/fault-injection-workload-cloud-relationship-cells.sh"
