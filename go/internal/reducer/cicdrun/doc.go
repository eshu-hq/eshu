// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cicdrun materializes the ci_cd_run_correlation reducer domain: it
// joins provider CI/CD run facts (ci.run, ci.artifact,
// ci.environment_observation, ci.deployment_event, ci.trigger_edge, ci.step,
// ci.workflow_image_evidence) with reducer-owned container-image identity
// evidence, and publishes one durable
// [CICDRunCorrelationDecision] per provider run.
//
// Deployment events attach to runs exact-first: a deployment_status
// log_url that is a strict GitHub Actions run URL naming one in-scope
// run attaches there and nowhere else, because a deployment's sha is the
// deployed commit and routinely differs from the deploying run's head
// sha. A valid log_url pins the event to its run -- several attempts
// sha-tie-break only among themselves, and an out-of-scope run fails
// closed; only an event with no valid log_url run id keeps the sha
// fan-out (#13512). The repository gate and promotable-state rules apply
// on both paths.
//
// [CICDRunCorrelationHandler.Handle]: loads the scope generation's ci.* facts
// (expanding a run-less artifact, deployment-event, or environment-observation
// delta generation into a bounded historical rebuild
// when needed, see ci_cd_run_correlation_patch.go), decodes them through the
// sdk/go/factschema typed seam, joins them against reducer-owned
// container-image identity evidence loaded across scopes, and writes exact,
// derived, ambiguous, unresolved, and rejected decisions so downstream
// domains (supply_chain_impact) can see both truth and suppressed evidence.
// A cross-scope join runs behind the #5709 producer-readiness floor
// ([crossscope.CheckProducerReadinessBeforeLoadWithLedger]): a correlation
// that would otherwise run before the container_image_identity scope
// activates defers instead of writing a durable "no answer." The wait is
// anchored on the shared readiness-wait ledger, so the bound survives
// supersession (#6814).
//
// This package imports [github.com/eshu-hq/eshu/go/internal/reducer/contract]
// (the dependency-neutral domain/intent/result vocabulary),
// [github.com/eshu-hq/eshu/go/internal/reducer/crossscope] (the shared
// cross-scope readiness floor), [github.com/eshu-hq/eshu/go/internal/reducer/factdecode]
// (quarantine partitioning and telemetry recording),
// [github.com/eshu-hq/eshu/go/internal/reducer/factload] (the scoped fact
// loader), [github.com/eshu-hq/eshu/go/internal/reducer/factwrite] (batched
// fact-row inserts), [github.com/eshu-hq/eshu/go/internal/reducer/payloadcore]
// (deref/trim/convert helpers), and
// [github.com/eshu-hq/eshu/go/internal/reducer/schemadecode] (the typed-payload
// decode seam), plus [github.com/eshu-hq/eshu/go/internal/facts] and the
// generated sdk/go/factschema/cicdrun/v1 package. It must never import the
// parent reducer package or a sibling domain-family subpackage, so the
// dependency direction stays one-way.
//
// An optional CICDReadModelProjector hook (ReadModelProjector) runs after the
// correlation write with the generation's own facts, captured before the
// cross-scope patch load, and projects runs and deployments into
// cicd_runs_current and cicd_deployments_current (#12257). Its error fails
// the intent; its quarantine is deduplicated with the handler's.
//
// An optional CICDGraphProjector hook (GraphProjector) runs after it with the
// same facts and patch snapshot, plus the exact container_image decisions as
// run images, and projects CIRun and CIDeployment nodes into the Neo4j
// supply-chain graph (#12258). Its error fails the intent.
package cicdrun
