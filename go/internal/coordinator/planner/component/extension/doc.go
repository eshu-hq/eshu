// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package extension builds deterministic workflow rows for
// one claim-capable generic component extension instance.
//
// The planner parses the collector instance's `eshu.component.instance.v1`
// activation configuration through activation.ParseConfig, derives
// claim identity from an optional host claim or the component identity
// otherwise, and emits requested-scope metadata that omits raw host
// configuration paths and credentials. It performs no network, credential,
// or database work, and it never imports the root coordinator package: the
// shared activation-configuration contract lives in the dependency-neutral
// component/activation package, not here, so root's unrelated callers of
// that contract (the PagerDuty scheduler, the governance-audit event
// builder) never need to depend on this package. PlanRequest.TriggerKind is
// empty for the scheduled path (a schedule run, or a bootstrap run for a
// bootstrap instance); the AWS freshness component route sets
// workflow.TriggerKindWebhook (#12470), and any other value is rejected. The
// run ID carries the trigger kind. Callers retain
// responsibility for clocks, scheduling, hosted extension egress
// authorization, durable admission, retries, queue and lease behavior, and
// telemetry.
package extension
