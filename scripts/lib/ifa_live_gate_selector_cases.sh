#!/usr/bin/env bash
# shellcheck shell=bash disable=SC2034
# Concrete trigger|path fixtures for the real IFA live-gate registry matcher.
# Patterns appear once per representative path so wildcard drift cannot hide
# behind a string-only workflow/registry check.
#
# The negative controls live in the sibling file sourced immediately below:
# ifa_live_gate_negative_seams (paths that must select neither live gate) and
# ifa_live_gate_negative_gate_seams (path|required|forbidden, for a path that
# must keep selecting one gate and must not have been widened onto another --
# ifa-dead-letter-matrix is the case that needed it). They were split out when
# this file reached 488 of the blocking 500-line cap; both halves are covered
# by the scripts/lib/ifa_live_gate_*.sh trigger both live gates now carry
# (#6200), so unlike every earlier split in this directory the new half is
# not dark.
#
# Sourced by variable path, which go/tools/internal/cigates/scripttrigger.go's
# sourced-to-triggered drift walk cannot resolve -- the rg pin below is what
# stops the source line from being quietly deleted, matching the pin
# test-ifa-determinism-registry-lockstep-cases.sh puts on this file.
ifa_live_gate_negative_cases_lib="${BASH_SOURCE[0]%/*}/ifa_live_gate_negative_cases.sh"
rg --quiet --fixed-strings --line-regexp -- 'source "${ifa_live_gate_negative_cases_lib}"' "${BASH_SOURCE[0]}" ||
	{
		printf 'ifa_live_gate_selector_cases: negative controls must be sourced from scripts/lib/ifa_live_gate_negative_cases.sh\n' >&2
		exit 1
	}
# shellcheck source=scripts/lib/ifa_live_gate_negative_cases.sh
source "${ifa_live_gate_negative_cases_lib}"

# The determinism-only seams took the same split at 491 lines. Same variable-path
# source and the same rg pin, for the same reason: the drift walk cannot resolve
# the path, so nothing else would notice the source line being deleted -- and a
# deleted source leaves the consuming loop iterating an unset array, which under
# `set -u` is a hard error and under anything laxer is silent zero coverage.
ifa_live_gate_determinism_only_cases_lib="${BASH_SOURCE[0]%/*}/ifa_live_gate_determinism_only_cases.sh"
rg --quiet --fixed-strings --line-regexp -- 'source "${ifa_live_gate_determinism_only_cases_lib}"' "${BASH_SOURCE[0]}" ||
	{
		printf 'ifa_live_gate_selector_cases: determinism-only seams must be sourced from scripts/lib/ifa_live_gate_determinism_only_cases.sh\n' >&2
		exit 1
	}
# shellcheck source=scripts/lib/ifa_live_gate_determinism_only_cases.sh
source "${ifa_live_gate_determinism_only_cases_lib}"

# The fault-only seams took the third split at 500 lines (#7284). Same
# variable-path source and rg pin as the two splits above, for the same reason.
ifa_live_gate_fault_only_cases_lib="${BASH_SOURCE[0]%/*}/ifa_live_gate_fault_only_cases.sh"
rg --quiet --fixed-strings --line-regexp -- 'source "${ifa_live_gate_fault_only_cases_lib}"' "${BASH_SOURCE[0]}" ||
	{
		printf 'ifa_live_gate_selector_cases: fault-only seams must be sourced from scripts/lib/ifa_live_gate_fault_only_cases.sh\n' >&2
		exit 1
	}
# shellcheck source=scripts/lib/ifa_live_gate_fault_only_cases.sh
source "${ifa_live_gate_fault_only_cases_lib}"

ifa_live_gate_common_seams=(
	'scripts/lib/ifa_live_gate_*.sh|scripts/lib/ifa_live_gate_selector_cases.sh'
	# The half this file was split into at 488 of the 500-line cap. Pinned
	# through the real matcher rather than read off the glob: this is the
	# first split in scripts/lib/ that does NOT go dark, and the assertion
	# that it does not is worth more than the sentence saying so.
	'scripts/lib/ifa_live_gate_*.sh|scripts/lib/ifa_live_gate_negative_cases.sh'
	'scripts/lib/ifa_live_gate_*.sh|scripts/lib/ifa_live_gate_determinism_only_cases.sh'
	'scripts/lib/ifa_live_gate_*.sh|scripts/lib/ifa_live_gate_fault_only_cases.sh'
	# Wildcard fixtures. The literals above cannot exercise a glob, and this
	# file's own contract is one representative PATH per pattern -- a
	# string-only registry/workflow comparison agrees just as happily on a
	# broken glob as on a working one. Concrete paths under each new wildcard
	# so a narrowed pattern (e.g. '**' quietly becoming '*', which does not
	# cross '/') fails here instead of silently selecting no gate for the most
	# common edit in the tree.
	'scripts/lib/ifa_family_registry/**|scripts/lib/ifa_family_registry/rows/01_sql_relationships.sh'
	'go/internal/storage/postgres/migrations/**|go/internal/storage/postgres/migrations/001_baseline.sql'
	'go/internal/storage/postgres/migrations/**|go/internal/storage/postgres/migrations/002_baseline_public_only.sql'
	'go/internal/graph/compat/**|go/internal/graph/compat/compatibility.go'
	'go/internal/graph/compat/**|go/internal/graph/compat/write_fence.go'
	'go/internal/projector/failure/retry.go|go/internal/projector/failure/retry.go'
	'go/internal/projector/decode/schema_version_admission.go|go/internal/projector/decode/schema_version_admission.go'
	'go/internal/storage/postgres/queue/failure_metadata.go|go/internal/storage/postgres/queue/failure_metadata.go'
	'go/internal/storage/postgres/queue/backoff.go|go/internal/storage/postgres/queue/backoff.go'
	'go/internal/storage/cypher/writer.go|go/internal/storage/cypher/writer.go'
	'go/internal/storage/cypher/phase_group_metadata.go|go/internal/storage/cypher/phase_group_metadata.go'
	'go/internal/storage/cypher/phase/group/sanitize.go|go/internal/storage/cypher/phase/group/sanitize.go'
	'go/internal/storage/cypher/statement_chunk.go|go/internal/storage/cypher/statement_chunk.go'
	'go/internal/storage/cypher/reconciliation/drift_metrics.go|go/internal/storage/cypher/reconciliation/drift_metrics.go'
	'go/internal/storage/postgres/lock/deferred_maintenance.go|go/internal/storage/postgres/lock/deferred_maintenance.go'
	'go/internal/storage/postgres/facts/keys/relationship_reference.go|go/internal/storage/postgres/facts/keys/relationship_reference.go'
	'go/internal/storage/postgres/relationship/*.go|go/internal/storage/postgres/relationship/store.go'
	'go/internal/storage/postgres/relationship/*.go|go/internal/storage/postgres/relationship/resolved.go'
	'go/internal/storage/postgres/backfill/*.go|go/internal/storage/postgres/backfill/engine.go'
	'go/internal/storage/postgres/backfill/*.go|go/internal/storage/postgres/backfill/generation_guard.go'
	'go/internal/storage/postgres/backfill/*.go|go/internal/storage/postgres/backfill/deferred_facts.go'
	'go/internal/storage/postgres/ingestion/flux_cross_repo_telemetry.go|go/internal/storage/postgres/ingestion/flux_cross_repo_telemetry.go'
	'go/internal/relationships/**|go/internal/relationships/resolver.go'
	'go/internal/relationships/**|go/internal/relationships/evidence.go'
	'go/internal/relationships/**|go/internal/relationships/tfstatebackend/resolver.go'
	'go/internal/runtime/data_stores.go|go/internal/runtime/data_stores.go'
	'go/internal/runtime/retry_policy.go|go/internal/runtime/retry_policy.go'
	'go/internal/storage/postgres/queue/projector/ack.go|go/internal/storage/postgres/queue/projector/ack.go'
	'go/internal/storage/postgres/queue/projector/config_state_drift_trigger_hook.go|go/internal/storage/postgres/queue/projector/config_state_drift_trigger_hook.go'
	'go/go.mod|go/go.mod'
	'go/go.sum|go/go.sum'
	# decode_codegraph.go and #6198's *submodule*.go (#6200). Same evidence
	# shape as the reducer block above: formerly-dark decode machinery first,
	# then the filenames the old list did name.
	# The two v1 packages the driven cassettes reach. A '*' here would not
	# cross '/', so these paths are what catches a narrowed pattern.
	'.github/workflows/ifa-proofs.yml|.github/workflows/ifa-proofs.yml'
	'specs/ci-gates.v1.yaml|specs/ci-gates.v1.yaml'
	'specs/ifa-materialized-edge-coverage.v1.yaml|specs/ifa-materialized-edge-coverage.v1.yaml'
	# The direct-materialization half of the same ledger (#6181). Both
	# halves are loaded by one gate run, so a change to either has to
	# retrigger both live matrices; the trigger is a literal, and this row
	# is what proves the real matcher SELECTS on it rather than proving
	# only that the string appears in the registry.
	'specs/ifa-materialized-edge-coverage-direct.v1.yaml|specs/ifa-materialized-edge-coverage-direct.v1.yaml'
	'go/tools/internal/ifa/graphdump/**|go/tools/internal/ifa/graphdump/canonical.go'
	'go/tools/internal/ifa/graphdump/**|go/tools/internal/ifa/graphdump/reader.go'
	'go/tools/cmd/ifa/**|go/tools/cmd/ifa/main.go'
	'go/tools/cmd/ifa/**|go/tools/cmd/ifa/assert_edges.go'
	'go/tools/internal/synth/gcp/**|go/tools/internal/synth/gcp/generator.go'
	'go/tools/internal/synth/gcp/**|go/tools/internal/synth/gcp/multiscope.go'
	# go/internal/reducer/** replaced ~40 hand-picked filenames on both live
	# gates (#6200). One pattern, so one seam entry would satisfy the string
	# checks -- and that is exactly the shape this file exists to distrust.
	# The paths below are the concrete evidence: the first block is files
	# that were DARK before the glob (no live gate re-ran when they changed),
	# the second is files the old literal list did name, kept so a glob
	# narrowed to something that no longer reaches them fails here instead of
	# quietly selecting nothing.
	'go/internal/reducer/**|go/internal/reducer/engine/admission/decision/admission_decisions.go'
	'go/internal/reducer/**|go/internal/reducer/workload/projection_helpers.go'
	'go/internal/reducer/**|go/internal/reducer/workload/candidate_loader.go'
	'go/internal/reducer/**|go/internal/reducer/intents/readiness/phase_publish.go'
	'go/internal/reducer/**|go/internal/reducer/intents/phase/repair/runner.go'
	# The five files that split off sql_relationships, the one reducer family
	# that had been pinned to two literal filenames. They decide which edges
	# `ifa assert-edges -domain sql_relationships` sees. #6061 moved them into
	# the sqlrelationship subpackage -- deeper, still under the same glob.
	'go/internal/reducer/**|go/internal/reducer/code/sql/relationship/delta_scope.go'
	'go/internal/reducer/**|go/internal/reducer/code/sql/relationship/intents.go'
	'go/internal/reducer/**|go/internal/reducer/code/sql/relationship/metadata.go'
	'go/internal/reducer/**|go/internal/reducer/code/sql/relationship/names.go'
	'go/internal/reducer/**|go/internal/reducer/code/sql/relationship/table_targets.go'
	# Previously-listed literals, now covered by the glob.
	'go/internal/reducer/**|go/internal/reducer/intent.go'
	'go/internal/reducer/**|go/internal/reducer/contract/domain.go'
	'go/internal/reducer/**|go/internal/reducer/facts/schema/factschema_decode_submodule.go'
	# go/internal/reducer/contract/ is a subpackage, and it arrived on main as
	# its own literal trigger (#6222) while this branch was open. The glob
	# subsumes it, so the literal is gone -- this seam is what proves the
	# subsumption, since "**" crossing a "/" is the one property the whole
	# replacement rests on.
	'go/internal/reducer/**|go/internal/reducer/contract/intent.go'
	# Previously fault-ONLY, and no longer: the glob is on both gates, so
	# these three now arm the determinism matrix as well. Listed here rather
	# than left in ifa_live_gate_fault_only_seams so the widening is written
	# down where the proof runs, not just in a commit message.
	'go/internal/reducer/**|go/internal/reducer/registry/defaults_additive_domains.go'
	'go/internal/reducer/**|go/internal/reducer/registry/defaults_additive_domains_cloud_nodes.go'
	'go/internal/reducer/**|go/internal/reducer/registry/defaults_additive_domains_gcp.go'
	'go/internal/storage/cypher/cloud/resource/node_writer.go|go/internal/storage/cypher/cloud/resource/node_writer.go'
	'go/internal/storage/cypher/cloud/resource/node_writer_teeth_off.go|go/internal/storage/cypher/cloud/resource/node_writer_teeth_off.go'
	'testdata/cassettes/gcpcloud/supply-chain-demo.json|testdata/cassettes/gcpcloud/supply-chain-demo.json'
	'testdata/golden/e2e-20repo-snapshot.json|testdata/golden/e2e-20repo-snapshot.json'
	'go/tools/cmd/golden-corpus-gate/main.go|go/tools/cmd/golden-corpus-gate/main.go'
	'go/tools/cmd/golden-corpus-gate/runner.go|go/tools/cmd/golden-corpus-gate/runner.go'
	'go/tools/cmd/golden-corpus-gate/drains.go|go/tools/cmd/golden-corpus-gate/drains.go'
	'go/tools/cmd/golden-corpus-gate/drains_readiness_classes.go|go/tools/cmd/golden-corpus-gate/drains_readiness_classes.go'
	'go/tools/cmd/golden-corpus-gate/shared.go|go/tools/cmd/golden-corpus-gate/shared.go'
	'go/tools/internal/goldengate/snapshot.go|go/tools/internal/goldengate/snapshot.go'
	'go/tools/internal/goldengate/evaluate_drains.go|go/tools/internal/goldengate/evaluate_drains.go'
	'go/tools/internal/goldengate/report.go|go/tools/internal/goldengate/report.go'
	'go/internal/replay/cassette/**|go/internal/replay/cassette/source.go'
	'go/internal/replay/cassette/**|go/internal/replay/cassette/format.go'
	'go/tools/internal/replay/concurrent/**|go/tools/internal/replay/concurrent/driver.go'
	'go/tools/internal/replay/concurrent/**|go/tools/internal/replay/concurrent/source.go'
	'go/internal/storage/postgres/ingestion/store.go|go/internal/storage/postgres/ingestion/store.go'
	'go/internal/storage/postgres/ingestion/queries.go|go/internal/storage/postgres/ingestion/queries.go'
	'go/internal/storage/postgres/ingestion/catalog*.go|go/internal/storage/postgres/ingestion/catalog_cache.go'
	'go/internal/storage/postgres/ingestion/catalog*.go|go/internal/storage/postgres/backfill/catalog.go'
	'go/internal/storage/postgres/backfill/*.go|go/internal/storage/postgres/backfill/generation_guard.go'
	'go/internal/storage/postgres/facts/streaming/*.go|go/internal/storage/postgres/facts/streaming/streaming.go'
	'go/internal/storage/postgres/internal/pgshared/fact_domain_families.go|go/internal/storage/postgres/internal/pgshared/fact_domain_families.go'
	'go/internal/storage/postgres/internal/pgshared/locked_write_batch.go|go/internal/storage/postgres/internal/pgshared/locked_write_batch.go'
	'go/internal/storage/postgres/internal/pgshared/reopen_epoch.go|go/internal/storage/postgres/internal/pgshared/reopen_epoch.go'
	'go/internal/storage/postgres/internal/pgshared/relationship_write.go|go/internal/storage/postgres/internal/pgshared/relationship_write.go'
	'go/internal/storage/postgres/internal/pgshared/sleep.go|go/internal/storage/postgres/internal/pgshared/sleep.go'
	'go/internal/storage/postgres/ingestion/reopen/*.go|go/internal/storage/postgres/ingestion/reopen/owed_wave.go'
	'go/internal/storage/postgres/facts.go|go/internal/storage/postgres/facts.go'
	'go/internal/storage/postgres/migrations/001_baseline.sql|go/internal/storage/postgres/migrations/001_baseline.sql'
	'go/cmd/bootstrap-data-plane/schema_adoption.go|go/cmd/bootstrap-data-plane/schema_adoption.go'
	'go/internal/graph/schema*.go|go/internal/graph/schema.go'
	'go/internal/graph/schema*.go|go/internal/graph/schema_application.go'
	'go/internal/graph/schema*.go|go/internal/graph/schema_execution.go'
	'go/cmd/ingester/config.go|go/cmd/ingester/config.go'
	'go/internal/projector/service.go|go/internal/projector/service.go'
	'go/internal/projector/service_superseded.go|go/internal/projector/service_superseded.go'
	'go/internal/storage/postgres/queue/projector/queue.go|go/internal/storage/postgres/queue/projector/queue.go'
	'go/internal/storage/postgres/queue/projector/claim_pool_sql.go|go/internal/storage/postgres/queue/projector/claim_pool_sql.go'
	'go/internal/storage/postgres/queue/projector/claim_sql.go|go/internal/storage/postgres/queue/projector/claim_sql.go'
	'go/internal/storage/postgres/queue/projector/scan.go|go/internal/storage/postgres/queue/projector/scan.go'
	'go/internal/storage/postgres/queue/projector/sql.go|go/internal/storage/postgres/queue/projector/sql.go'
	'go/internal/storage/cypher/canonical/writer/options.go|go/internal/storage/cypher/canonical/writer/options.go'
	'go/internal/storage/cypher/instrumented.go|go/internal/storage/cypher/instrumented.go'
	'go/internal/storage/cypher/retry/executor.go|go/internal/storage/cypher/retry/executor.go'
	'go/internal/storage/cypher/retryable_error.go|go/internal/storage/cypher/retryable_error.go'
	'go/internal/storage/cypher/timeout_executor.go|go/internal/storage/cypher/timeout_executor.go'
	'go/internal/graph/pressure/**|go/internal/graph/pressure/backpressure.go'
	'go/internal/graph/pressure/**|go/internal/graph/pressure/materializer_backpressure.go'
	'go/internal/app/reducer/observed_service_wiring.go|go/internal/app/reducer/observed_service_wiring.go'
	'go/internal/app/reducer/graph/neo4j_wiring.go|go/internal/app/reducer/graph/neo4j_wiring.go'
	'go/internal/app/reducer/graph/executor_adapters.go|go/internal/app/reducer/graph/executor_adapters.go'
	'go/internal/app/reducer/graph/write_backpressure_wiring.go|go/internal/app/reducer/graph/write_backpressure_wiring.go'
	'go/internal/app/reducer/telemetry/worker_gauge.go|go/internal/app/reducer/telemetry/worker_gauge.go'
	'go/internal/storage/postgres/queue/reducer/queue.go|go/internal/storage/postgres/queue/reducer/queue.go'
	'go/internal/storage/postgres/queue/reducer/batch.go|go/internal/storage/postgres/queue/reducer/batch.go'
	'go/internal/storage/postgres/queue/reducer/batch_query.go|go/internal/storage/postgres/queue/reducer/batch_query.go'
	'go/internal/storage/postgres/queue/reducer/helpers.go|go/internal/storage/postgres/queue/reducer/helpers.go'
	'go/internal/storage/postgres/queue/reducer/readiness_sql.go|go/internal/storage/postgres/queue/reducer/readiness_sql.go'
	'go/internal/storage/postgres/queue/reducer/validation.go|go/internal/storage/postgres/queue/reducer/validation.go'
	'go/internal/storage/postgres/queue/reducer/ack.go|go/internal/storage/postgres/queue/reducer/ack.go'
	# go/tools/internal/ifa/*.go replaced 12 filenames and two <family>_* globs on
	# both live gates (#6200). Formerly-dark paths first -- the shared Odù
	# machinery every family's derivation runs through, and the two compiled
	# Odù the issue's own follow-up comment named -- then paths the old list
	# did cover, so a narrowed pattern fails here instead of arming nothing.
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/code_call_family_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/rationale_family_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/catalog.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/expectations.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/coverage.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/roundtrip.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/schema.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/sql_relationship_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/repo_dependency_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/symbol_runtime_family_cassette.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/catalog_seed.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/codeowners_family_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/documentation_family_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/submodule_pin_family_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/symbol_runtime_family_odu.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/repo_dependency_family_catalog.go'
	'go/tools/internal/ifa/*.go|go/tools/internal/ifa/workload_dependency_family_odu.go'
	'go/tools/internal/ifa/materializededges/**|go/tools/internal/ifa/materializededges/code_calls.go'
	'go/tools/internal/ifa/materializededges/**|go/tools/internal/ifa/materializededges/documentation.go'
	'testdata/cassettes/documentation/**|testdata/cassettes/documentation/ifa-documentation-family.json'
	'go/tools/internal/ifa/testdata/documentation/**|go/tools/internal/ifa/testdata/documentation/ifa-documentation-family-live-expected-edges.json'
	'go/internal/storage/cypher/edge/writer/*documentation*.go|go/internal/storage/cypher/edge/writer/documentation_labels.go'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_documentation_live.sh'
	'go/tools/internal/ifa/materializededges/**|go/tools/internal/ifa/materializededges/codeowners.go'
	'go/internal/storage/cypher/*codeowners*.go|go/internal/storage/cypher/canonical_codeowners_edges.go'
	'go/internal/storage/cypher/canonical/node/codeowners_edges.go|go/internal/storage/cypher/canonical/node/codeowners_edges.go'
	'testdata/cassettes/codeowners/**|testdata/cassettes/codeowners/ifa-codeowners-family.json'
	'go/tools/internal/ifa/testdata/codeowners/**|go/tools/internal/ifa/testdata/codeowners/ifa-codeowners-family-expected-edges.json'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_codeowners_live.sh'
	# submodule_pin_edges (#6002): offline Odù/catalog/cassette landed with no
	# gate trigger at all (`rg -c submodule specs/ci-gates.v1.yaml` returned 0
	# before this row), so this family had never retriggered either live gate
	# on any of these paths -- the gate was dark for its entire surface, not
	# merely for the new live lib. Its Odù and catalog rows moved into the
	# go/tools/internal/ifa/*.go group near the top of this array when #6200
	# replaced the family's filenames with the package glob; what remains
	# here is the family's own non-ifa surface.
	'go/tools/internal/ifa/materializededges/**|go/tools/internal/ifa/materializededges/submodule_pin.go'
	# The SDK-side decode seam (DecodeSubmodulePin, FactKindSubmodulePin)
	# above misses it. #6198 covered it with a '*submodule*.go' row here;
	# #6200 replaced that with the package glob, whose rows are grouped near
	# the top of this array (decode_submodule.go and fact_kinds_submodule.go
	# are both in that group).
	'go/internal/storage/cypher/*submodule*.go|go/internal/storage/cypher/canonical_submodule_edges.go'
	'go/internal/storage/cypher/canonical/node/submodule_edges.go|go/internal/storage/cypher/canonical/node/submodule_edges.go'
	'testdata/cassettes/submodulepin/**|testdata/cassettes/submodulepin/ifa-submodule-pin-family.json'
	'go/tools/internal/ifa/testdata/submodulepin/**|go/tools/internal/ifa/testdata/submodulepin/ifa-submodule-pin-family-expected-edges.json'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_submodule_pin_live.sh'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_inheritance_live.sh'
	'scripts/lib/ifa_fault_injection_inheritance_cells.sh|scripts/lib/ifa_fault_injection_inheritance_cells.sh'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_shell_exec_live.sh'
	'scripts/lib/ifa_fault_injection_shell_exec_cells.sh|scripts/lib/ifa_fault_injection_shell_exec_cells.sh'
	# handles_route/runs_in/invokes_cloud_action trio (#5995/#6000/#5997).
	# Measured per-path with `ci-gates select --tier ci-heavy`, not assumed
	# from a sibling: ifa_symbol_runtime_live.sh is sourced by BOTH gates
	# (verify-ifa-determinism.sh directly; verify-ifa-fault-injection.sh
	# transitively via ifa_fault_injection_sources.sh) -- common seam. Its
	# fault-cells sibling is fault-ONLY (see ifa_live_gate_fault_only_seams
	# below): verify-ifa-determinism.sh never sources a *_cells.sh file for
	# any family, so following the inheritance/shell_exec pair's BOTH-gates
	# placement here would have been wrong -- submodule_pin's cells file
	# (fault-only, below) is the correct precedent, not theirs.
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_symbol_runtime_live.sh'
	# One shared cassette + Odù (symbolRuntimeFamilyOdu() is registered in
	# catalog_seed.go's catalogSeed, so it is live-binary-consumed by both
	# gates), three SEPARATE expected-edge directories -- one per family's
	# own exact-set assertion. symbol_runtime_family_cassette.go and
	# go/internal/reducer/{ifa_family_registry_anchor,
	# materialized_edge_family_blocker_shape}_test.go used to be excluded
	# here as Go-test-only, on the grounds that no binary either live gate
	# invokes ever reads them. #6200 retired that carve-out: all three sit
	# inside packages both gates now glob, and file membership rather than
	# call graph is what decides whether an edit reaches the binary. The
	# cassette file has its own row in the ifa package group near the top of
	# this array.
	'testdata/cassettes/symbolruntime/**|testdata/cassettes/symbolruntime/ifa-symbol-runtime-family.json'
	'go/tools/internal/ifa/testdata/handlesroute/**|go/tools/internal/ifa/testdata/handlesroute/ifa-handles-route-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/runsin/**|go/tools/internal/ifa/testdata/runsin/ifa-runs-in-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/invokescloudaction/**|go/tools/internal/ifa/testdata/invokescloudaction/ifa-invokes-cloud-action-family-expected-edges.json'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_deployable_unit_live.sh'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_deployable_unit_live_diagnostics.sh'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_deployable_unit_live_converge.sh'
	'go/cmd/bootstrap-data-plane/main.go|go/cmd/bootstrap-data-plane/main.go'
	'go/cmd/reducer/main.go|go/cmd/reducer/main.go'
	'go/internal/app/reducer/run.go|go/internal/app/reducer/run.go'
	'go/internal/app/reducer/config_projection.go|go/internal/app/reducer/config_projection.go'
	'go/internal/storage/cypher/canonical/node/code_call_edges.go|go/internal/storage/cypher/canonical/node/code_call_edges.go'
	'go/internal/storage/cypher/payload_accessors.go|go/internal/storage/cypher/payload_accessors.go'
	'go/internal/storage/cypher/canonical/node/instantiates_edges.go|go/internal/storage/cypher/canonical/node/instantiates_edges.go'
	'go/internal/storage/cypher/edge/writer/writer.go|go/internal/storage/cypher/edge/writer/writer.go'
	'go/internal/storage/cypher/canonical_retract.go|go/internal/storage/cypher/canonical_retract.go'
	'go/internal/storage/cypher/edge/writer/retract*.go|go/internal/storage/cypher/edge/writer/retract.go'
	'go/internal/storage/cypher/edge/writer/retract*.go|go/internal/storage/cypher/edge/writer/retract_scope.go'
	'go/internal/content/writer.go|go/internal/content/writer.go'
	'go/internal/projector/canonical/builder.go|go/internal/projector/canonical/builder.go'
	'go/internal/projector/canonical/codegraph_extract.go|go/internal/projector/canonical/codegraph_extract.go'
	'go/internal/projector/canonical/delta.go|go/internal/projector/canonical/delta.go'
	'go/internal/projector/decode/codegraph.go|go/internal/projector/decode/codegraph.go'
	'go/internal/projector/decode/fact_kind.go|go/internal/projector/decode/fact_kind.go'
	'go/internal/projector/canonical/materialization.go|go/internal/projector/canonical/materialization.go'
	'go/internal/projector/runtime/projection.go|go/internal/projector/runtime/projection.go'
	'go/internal/projector/runtime/reducer_intent.go|go/internal/projector/runtime/reducer_intent.go'
	'go/internal/projector/decode/payload.go|go/internal/projector/decode/payload.go'
	'go/internal/projector/runtime/phase.go|go/internal/projector/runtime/phase.go'
	'go/internal/projector/canonical/entity_identity.go|go/internal/projector/canonical/entity_identity.go'
	'go/internal/projector/runtime/stages.go|go/internal/projector/runtime/stages.go'
	'go/cmd/ingester/main.go|go/cmd/ingester/main.go'
	'go/cmd/ingester/wiring.go|go/cmd/ingester/wiring.go'
	'go/internal/storage/cypher/canonical/writer/writer.go|go/internal/storage/cypher/canonical/writer/writer.go'
	'go/internal/storage/cypher/canonical/writer/phases.go|go/internal/storage/cypher/canonical/writer/phases.go'
	'go/internal/storage/cypher/canonical/writer/entities.go|go/internal/storage/cypher/canonical/writer/entities.go'
	'go/internal/storage/cypher/canonical/node/templates.go|go/internal/storage/cypher/canonical/node/templates.go'
	'go/internal/storage/cypher/canonical/writer/retract.go|go/internal/storage/cypher/canonical/writer/retract.go'
	'go/internal/storage/cypher/canonical/writer/delta_retract.go|go/internal/storage/cypher/canonical/writer/delta_retract.go'
	'go/internal/storage/cypher/canonical/node/retract_labels.go|go/internal/storage/cypher/canonical/node/retract_labels.go'
	'go/internal/storage/postgres/code_call_intent_writer.go|go/internal/storage/postgres/code_call_intent_writer.go'
	'go/internal/storage/postgres/active_fact_reads_overlay.go|go/internal/storage/postgres/active_fact_reads_overlay.go'
	'go/internal/storage/postgres/facts/active/code_call_symbols.go|go/internal/storage/postgres/facts/active/code_call_symbols.go'
	'go/internal/storage/postgres/facts_filtered.go|go/internal/storage/postgres/facts_filtered.go'
	'go/internal/storage/postgres/facts/payload/json.go|go/internal/storage/postgres/facts/payload/json.go'
	'go/internal/storage/postgres/intents/*.go|go/internal/storage/postgres/intents/acceptance_writer.go'
	'go/internal/storage/postgres/intents/*.go|go/internal/storage/postgres/intents/acceptance.go'
	'go/internal/storage/postgres/intents/*.go|go/internal/storage/postgres/intents/acceptance_rowcount_test.go'
	'go/internal/storage/postgres/accepted_generation.go|go/internal/storage/postgres/accepted_generation.go'
	'go/internal/storage/postgres/phase/*.go|go/internal/storage/postgres/phase/store.go'
	'go/internal/storage/postgres/queue/reducer/conflict.go|go/internal/storage/postgres/queue/reducer/conflict.go'
	'go/internal/storage/postgres/schema.go|go/internal/storage/postgres/schema.go'
	'go/internal/storage/postgres/schema_bootstrap_lock.go|go/internal/storage/postgres/schema_bootstrap_lock.go'
	'go/internal/storage/postgres/intents/*.go|go/internal/storage/postgres/intents/store.go'
	'go/internal/storage/postgres/intents/*.go|go/internal/storage/postgres/intents/upsert.go'
	'go/internal/storage/postgres/intents/*.go|go/internal/storage/postgres/intents/history.go'
	'go/internal/storage/postgres/intents/*.go|go/internal/storage/postgres/intents/partition_candidates.go'
	'go/internal/app/reducer/config.go|go/internal/app/reducer/config.go'
	'go/internal/app/reducer/main_helpers.go|go/internal/app/reducer/main_helpers.go'
	'go/internal/replay/canonical.go|go/internal/replay/canonical.go'
	'go/internal/storage/cypher/canonical/node/rationale_edges.go|go/internal/storage/cypher/canonical/node/rationale_edges.go'
	'go/internal/storage/cypher/edge/writer/rationale_labels.go|go/internal/storage/cypher/edge/writer/rationale_labels.go'
	'go/internal/storage/cypher/canonical.go|go/internal/storage/cypher/canonical.go'
	'go/internal/storage/cypher/backpressure_executor.go|go/internal/storage/cypher/backpressure_executor.go'
	'testdata/cassettes/rationale/**|testdata/cassettes/rationale/ifa-rationale-family.json'
	'testdata/cassettes/rationale/**|testdata/cassettes/rationale/ifa-rationale-family-delta.json'
	'go/tools/internal/ifa/testdata/rationale/**|go/tools/internal/ifa/testdata/rationale/ifa-rationale-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/rationale/**|go/tools/internal/ifa/testdata/rationale/ifa-rationale-family-delta-live-expected-records.json'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_rationale_live.sh'
	'go/internal/storage/cypher/canonical/inheritance/implements.go|go/internal/storage/cypher/canonical/inheritance/implements.go'
	'go/internal/storage/cypher/canonical_inheritance_retract.go|go/internal/storage/cypher/canonical_inheritance_retract.go'
	'go/internal/storage/cypher/edge/writer/inheritance_labels.go|go/internal/storage/cypher/edge/writer/inheritance_labels.go'
	'go/internal/storage/cypher/edge/writer/shell_exec.go|go/internal/storage/cypher/edge/writer/shell_exec.go'
	'testdata/cassettes/inheritance/**|testdata/cassettes/inheritance/ifa-inheritance-family.json'
	'testdata/cassettes/shellexec/**|testdata/cassettes/shellexec/ifa-shell-exec-family.json'
	'go/tools/internal/ifa/testdata/inheritance/**|go/tools/internal/ifa/testdata/inheritance/ifa-inheritance-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/shellexec/**|go/tools/internal/ifa/testdata/shellexec/ifa-shell-exec-family-expected-edges.json'
	'scripts/lib/ifa_family_*.sh|scripts/lib/ifa_family_fixtures.sh'
	'scripts/lib/ifa_*_live*.sh|scripts/lib/ifa_repo_dependency_live.sh'
	'scripts/lib/ifa_fault_injection_repo_dependency_cells.sh|scripts/lib/ifa_fault_injection_repo_dependency_cells.sh'
	'scripts/tests/test-ifa-fault-injection-repo-dependency-cases.sh|scripts/tests/test-ifa-fault-injection-repo-dependency-cases.sh'
	'testdata/cassettes/repodependency/**|testdata/cassettes/repodependency/ifa-repo-dependency-family.json'
	'go/tools/internal/ifa/testdata/repodependency/**|go/tools/internal/ifa/testdata/repodependency/ifa-repo-dependency-family-expected-edges.json'
	# kubernetes_namespace_environment + iam_instance_profile_role (#6228, #6309):
	# moved here from the determinism-only table when the fault cells landed.
	# iam_can_assume, iam_can_perform, ec2_uses_profile, and s3_logs_to join
	# them with the #6228 fault halves: same move, same reason.
	'go/internal/storage/cypher/kubernetes/namespace.go|go/internal/storage/cypher/kubernetes/namespace.go'
	'go/internal/storage/cypher/cloud/aws/iam/instance_profile_role_edge_writer.go|go/internal/storage/cypher/cloud/aws/iam/instance_profile_role_edge_writer.go'
	'go/internal/storage/cypher/cloud/aws/iam/can_assume_edge_writer.go|go/internal/storage/cypher/cloud/aws/iam/can_assume_edge_writer.go'
	'go/internal/storage/cypher/cloud/aws/ec2/uses_profile_edge_writer.go|go/internal/storage/cypher/cloud/aws/ec2/uses_profile_edge_writer.go'
	'go/internal/storage/cypher/cloud/aws/s3/logs_to_edge_writer.go|go/internal/storage/cypher/cloud/aws/s3/logs_to_edge_writer.go'
	'testdata/cassettes/kubernetesnamespaceenvironment/**|testdata/cassettes/kubernetesnamespaceenvironment/ifa-kubernetes-namespace-environment-family.json'
	'testdata/cassettes/iaminstanceprofilerole/**|testdata/cassettes/iaminstanceprofilerole/ifa-iam-instance-profile-role-family.json'
	'testdata/cassettes/iamcanassume/**|testdata/cassettes/iamcanassume/ifa-iam-can-assume-family.json'
	'testdata/cassettes/ec2usesprofile/**|testdata/cassettes/ec2usesprofile/ifa-ec2-uses-profile-family.json'
	'testdata/cassettes/s3logsto/**|testdata/cassettes/s3logsto/ifa-s3-logs-to-family.json'
	'go/tools/internal/ifa/testdata/kubernetesnamespaceenvironment/**|go/tools/internal/ifa/testdata/kubernetesnamespaceenvironment/ifa-kubernetes-namespace-environment-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/iaminstanceprofilerole/**|go/tools/internal/ifa/testdata/iaminstanceprofilerole/ifa-iam-instance-profile-role-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/iamcanassume/**|go/tools/internal/ifa/testdata/iamcanassume/ifa-iam-can-assume-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/ec2usesprofile/**|go/tools/internal/ifa/testdata/ec2usesprofile/ifa-ec2-uses-profile-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/s3logsto/**|go/tools/internal/ifa/testdata/s3logsto/ifa-s3-logs-to-family-expected-edges.json'
	'scripts/lib/ifa_fault_injection_kubernetes_namespace_environment_cells.sh|scripts/lib/ifa_fault_injection_kubernetes_namespace_environment_cells.sh'
	'scripts/lib/ifa_fault_injection_iam_instance_profile_role_cells.sh|scripts/lib/ifa_fault_injection_iam_instance_profile_role_cells.sh'
	'scripts/lib/ifa_fault_injection_iam_can_assume_cells.sh|scripts/lib/ifa_fault_injection_iam_can_assume_cells.sh'
	# iam_can_perform (#6228 fault half): cassette and expected-edge set
	# moved here from the determinism-only table when the fault cells
	# landed; writer and cells are new common seams beside the siblings.
	'go/internal/storage/cypher/cloud/aws/iam/can_perform_edge_writer.go|go/internal/storage/cypher/cloud/aws/iam/can_perform_edge_writer.go'
	'testdata/cassettes/iamcanperform/**|testdata/cassettes/iamcanperform/ifa-iam-can-perform-family.json'
	'go/tools/internal/ifa/testdata/iamcanperform/**|go/tools/internal/ifa/testdata/iamcanperform/ifa-iam-can-perform-family-expected-edges.json'
	'scripts/lib/ifa_fault_injection_iam_can_perform_cells.sh|scripts/lib/ifa_fault_injection_iam_can_perform_cells.sh'
	# ec2_uses_profile (#6228 fault half): writer, cassette, and expected-edge
	# set already selected both gates since the determinism half; the fault
	# half adds only the cells file beside the siblings.
	'scripts/lib/ifa_fault_injection_ec2_uses_profile_cells.sh|scripts/lib/ifa_fault_injection_ec2_uses_profile_cells.sh'
	# s3_logs_to (#6228 fault half): cells are a new common seam beside the
	# siblings; writer, cassette, and expected-edge set moved here from the
	# determinism-only table alongside, above.
	'scripts/lib/ifa_fault_injection_s3_logs_to_cells.sh|scripts/lib/ifa_fault_injection_s3_logs_to_cells.sh'
	# iam_escalation (#6228 fault half): cassette and expected-edge set
	# moved here from the determinism-only table when the fault cells
	# landed; writer and cells are new common seams beside the siblings.
	'go/internal/storage/cypher/cloud/aws/iam/escalation_edge_writer.go|go/internal/storage/cypher/cloud/aws/iam/escalation_edge_writer.go'
	'testdata/cassettes/iamescalation/**|testdata/cassettes/iamescalation/ifa-iam-escalation-family.json'
	'go/tools/internal/ifa/testdata/iamescalation/**|go/tools/internal/ifa/testdata/iamescalation/ifa-iam-escalation-family-expected-edges.json'
	'scripts/lib/ifa_fault_injection_iam_escalation_cells.sh|scripts/lib/ifa_fault_injection_iam_escalation_cells.sh'
	# authenticates_vault_role (#6228 slice A full build): writer, cassette,
	# expected-edge set, and cells are new common seams beside the siblings;
	# the Odù stays in the determinism-only table (the fault cells drive the
	# committed cassette JSON, never the Odù source).
	'go/internal/storage/cypher/cloud/aws/iam/secrets_graph_writer.go|go/internal/storage/cypher/cloud/aws/iam/secrets_graph_writer.go'
	'go/internal/storage/cypher/cloud/aws/iam/secrets_graph_cypher.go|go/internal/storage/cypher/cloud/aws/iam/secrets_graph_cypher.go'
	'testdata/cassettes/authenticatesvaultrole/**|testdata/cassettes/authenticatesvaultrole/ifa-authenticates-vault-role-family.json'
	'go/tools/internal/ifa/testdata/authenticatesvaultrole/**|go/tools/internal/ifa/testdata/authenticatesvaultrole/ifa-authenticates-vault-role-family-expected-edges.json'
	'scripts/lib/ifa_fault_injection_authenticates_vault_role_cells.sh|scripts/lib/ifa_fault_injection_authenticates_vault_role_cells.sh'
	# uses_vault_policy (#6228 slice A full build): cassette, expected-edge
	# set, and cells are new common seams beside the siblings; the Odù stays
	# in the determinism-only table and the writer seam above already covers
	# this family's templates (same file).
	'testdata/cassettes/usesvaultpolicy/**|testdata/cassettes/usesvaultpolicy/ifa-uses-vault-policy-family.json' 'testdata/cassettes/grantssecretread/**|testdata/cassettes/grantssecretread/ifa-grants-secret-read-family.json' 'testdata/cassettes/assumesiamrole/**|testdata/cassettes/assumesiamrole/ifa-assumes-iam-role-family.json' 'testdata/cassettes/usesserviceaccount/**|testdata/cassettes/usesserviceaccount/ifa-uses-service-account-family.json'  # vault siblings, packed for the 500-line cap
	'go/tools/internal/ifa/testdata/usesvaultpolicy/**|go/tools/internal/ifa/testdata/usesvaultpolicy/ifa-uses-vault-policy-family-expected-edges.json' 'go/tools/internal/ifa/testdata/grantssecretread/**|go/tools/internal/ifa/testdata/grantssecretread/ifa-grants-secret-read-family-expected-edges.json' 'go/tools/internal/ifa/testdata/assumesiamrole/**|go/tools/internal/ifa/testdata/assumesiamrole/ifa-assumes-iam-role-family-expected-edges.json' 'go/tools/internal/ifa/testdata/usesserviceaccount/**|go/tools/internal/ifa/testdata/usesserviceaccount/ifa-uses-service-account-family-expected-edges.json'  # vault siblings, packed for the 500-line cap
	'scripts/lib/ifa_fault_injection_uses_vault_policy_cells.sh|scripts/lib/ifa_fault_injection_uses_vault_policy_cells.sh' 'scripts/lib/ifa_fault_injection_grants_secret_read_cells.sh|scripts/lib/ifa_fault_injection_grants_secret_read_cells.sh' 'scripts/lib/ifa_fault_injection_assumes_iam_role_cells.sh|scripts/lib/ifa_fault_injection_assumes_iam_role_cells.sh' 'scripts/lib/ifa_fault_injection_uses_service_account_cells.sh|scripts/lib/ifa_fault_injection_uses_service_account_cells.sh'  # vault siblings, packed for the 500-line cap
	'go/internal/projector/canonical/import_extract.go|go/internal/projector/canonical/import_extract.go'
	'go/internal/projector/runtime/workload_dependency_cassette_admission_test.go|go/internal/projector/runtime/workload_dependency_cassette_admission_test.go'
	'go/internal/storage/postgres/relationship/reopen_correlation.go|go/internal/storage/postgres/relationship/reopen_correlation.go'
	'go/internal/storage/postgres/ingestion/*reopen*.go|go/internal/storage/postgres/ingestion/deployment_mapping_reopen.go'
	'go/internal/storage/cypher/edge/materialized/repo_dependency.go|go/internal/storage/cypher/edge/materialized/repo_dependency.go'
	'go/internal/storage/cypher/canonical_relationships.go|go/internal/storage/cypher/canonical_relationships.go'
	'specs/ifa-materialized-edge-coverage.v1.yaml|specs/ifa-materialized-edge-coverage.v1.yaml'
	# #6147 PR-0: sourced directly by verify-ifa-determinism.sh and
	# transitively by verify-ifa-fault-injection.sh (via
	# ifa_fault_generic_cells.sh); a wrong row changes what both live gates
	# actually drive/assert or which blocker a kill cell takes.
	'scripts/lib/ifa_family_*.sh|scripts/lib/ifa_family_registry.sh'
)
ifa_live_gate_direct_leaf_common_cases_lib="${BASH_SOURCE[0]%/*}/ifa_live_gate_direct_leaf_common_cases.sh"
rg --quiet --fixed-strings --line-regexp -- 'source "${ifa_live_gate_direct_leaf_common_cases_lib}"' "${BASH_SOURCE[0]}" ||
{
	printf 'ifa_live_gate_selector_cases: slice C/D live-leaf common seams must be sourced from scripts/lib/ifa_live_gate_direct_leaf_common_cases.sh\n' >&2
	exit 1
}
# shellcheck source=scripts/lib/ifa_live_gate_direct_leaf_common_cases.sh
source "${ifa_live_gate_direct_leaf_common_cases_lib}"
