// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package scannerimage implements the ADR-0001 split claim-plane core Postgres
// store for running-image scanner target discovery, canonical source/grant
// authority proof, core target/binding/attempt persistence, and bounded
// discovery cursor compare-and-set advancement.
//
// Unlike the legacy in-tree WorkflowControlStore scanner path, this package
// never reads or writes public.collector_instances, public.workflow_runs,
// public.workflow_work_items, or public.workflow_claims. Enabled producer
// identities and scanner registry_domains flow in from eshu-workflow via
// workflow.v1 ListCollectorInstances, and open-run deduplication flows in from
// workflow.v1 ListRuns.
package scannerimage
