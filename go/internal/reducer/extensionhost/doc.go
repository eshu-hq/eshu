// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package extensionhost runs reducer-sdk/v1alpha1 plugins for the reducer. A
// plugin receives one claim and its bounded facts on stdin and streams NDJSON
// intents on stdout. The host validates the whole stream, checks grants, and
// only then writes to the graph through the generic node and edge writers.
//
// Runners. OCIRunner launches a digest-pinned image with --network none,
// --read-only, --cap-drop ALL, and --security-opt no-new-privileges.
// ProcessRunner launches a local command from operator wiring with an
// allowlisted environment (KeepEnv), ScrubEnv, and TRACEPARENT/TRACESTATE
// injected from the run context. Neither passes a Postgres, Neo4j, or queue
// credential: credential-named environment entries are refused, and the host
// environment is never forwarded wholesale.
//
// Three gates. CheckInstall (install), NewHost plus the pre-launch check
// (activation), and the post-stream check (emission) apply one rule. A
// surface is core (a registered label, a registered edge type, or a finding
// kind with no "."), namespaced (under the producer prefix; see
// ProducerPrefix), or denied. Core surfaces need a live ReducerGrant from
// internal/contract/reducer for the producer, version, surface, name, claim
// domain, and claim scope kind. Namespaced surfaces need only the manifest declaration. An unreadable,
// corrupt, or absent grant source denies the whole run, namespaced surfaces
// included. The emission gate re-reads grants with a fresh clock after the
// stream is read and before any writer runs.
//
// All-or-nothing. Any framing, claim-echo, count, quota, surface, secret-key,
// grant, admission, or collision error commits zero intents. After admission,
// writes run in a fixed order (edge retracts, node retracts, node upserts,
// edge upserts). Each write is idempotent, so a writer failure is returned as
// a retryable ErrWrite and a retry converges. The host does not claim a
// cross-statement graph transaction.
//
// Routing scope. Only core nodes and edges reach a writer. Namespaced nodes
// and edges and all findings are admitted, validated, and counted
// (admitted_unrouted) but routed nowhere; namespaced persistence is a
// follow-up. The host never stamps truth level exact: confidence at or above
// DerivedConfidenceFloor maps to derived, anything lower to heuristic, and
// Input.InputTruthCeiling can clamp further. The ownership fence on every
// write (scope, evidence_source, rule_pack) comes from the host and the claim,
// never from the plugin.
//
// Edge identity. Every core edge upsert MERGEs on WriterKeyProperty, which the
// host stamps with "reducer/plugin/<producer id>" and refuses from a plugin.
// A core writer of the same edge type that keys on its own writer_key keeps a
// separate relationship between the same endpoints, so neither writer's
// upsert or retract reaches the other's edge. Grant a plugin a core edge type
// only while every core writer of that type is keyed this way.
//
// Telemetry. The host emits eshu_dp_reducer_extension_* metrics with closed
// labels, a reducer.extension.run span, and structured logs. Terminal
// telemetry deltas replay through runtime/replay under
// eshu_dp_extensionhost_reducer_telemetry_drops_total. Retraction keys appear
// in spans and logs only, never as metric labels.
package extensionhost
