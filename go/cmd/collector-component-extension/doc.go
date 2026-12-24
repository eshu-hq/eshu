// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main wires the component extension collector worker.
//
// The binary reads trusted, claim-capable component activations from the local
// component registry, launches the manifest-declared adapter through
// extensionhost, and commits accepted SDK facts through collector.ClaimedService.
// It supports the process adapter (local process) and the OCI adapter (a
// digest-pinned artifact run under container isolation, with the image taken
// only from the component's verified manifest artifact). It never gives
// extensions direct Postgres, graph, reducer, API, MCP, or workflow-control
// handles.
//
// For the vulnerability_intelligence kind the worker owns the extension's
// durable source state: sourceStateRecorder wires a vulnerability.Recorder from
// extensionhost/vulnerability that writes vulnerability_source_states from claim
// outcomes (#9420), because the extension itself has no storage handle.
//
// For the aws kind the worker wires AWS transient carry-forward (#12471):
// awsCarryForward builds an awscarry.Carrier over a carry.Store on the same
// database the ingestion committer writes to, and passes it as
// extensionhost.Config.AWSCarryForward. Every other kind gets nil. The
// carrier's age bound is ESHU_AWS_CARRY_FORWARD_MAX_AGE (default 72h, valid
// 1h to 720h, read for the aws kind only); an invalid value fails startup
// naming the variable, and no value disables the bound.
//
// The worker bounds satellite execution via ESHU_COMPONENT_COLLECTOR_MAX_EXECUTION_DURATION
// (default 30m, or ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL when larger),
// decoupled from the heartbeat-renewed claim lease TTL (#12854).
//
// The extension-host cutover gate (eshu-hq/eshu#8877 leaf 1) is default-off:
// without ESHU_EXTENSIONHOST_CUTOVER_ENABLED every route stays in-tree.
// When enabled with the claim-plane URL and a producer pin matching the
// verified manifest, claims flow through the claim-plane client, commits
// take the plane commit fence, slot-scope run reads stay on core Postgres,
// and live-grant re-reads go through the cutover gate.
//
// Passing -mode=cassette -cassette-file=<path> switches the binary to
// credential-free replay over a recorded JSON cassette file through
// collector.Service for the golden-corpus gate.
package main
