// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rulepack runs validated correlation-pack/v1 packs as reducer domains.
//
// A pack document says what to correlate; a manifest entry says where it runs
// (domain, worker lane, readiness gate), what it may write (grants), and which
// digest an operator pinned. Compile joins the two into a CompiledPack, failing
// closed on a digest mismatch, a missing pin for an external pack, an unknown
// lane, readiness keyspace or phase, provenance prefix, and any label, edge type, endpoint, or property the entry does
// not grant or the graph schema does not register. LoadEmbedded compiles the
// first-party bundle; LoadExternal compiles an opt-in operator directory
// through an os.Root with size caps applied before decode.
//
// Handler executes one CompiledPack end to end: readiness gate (a typed
// NodesNotReadyError carrying the one shared non-counting failure class), prior
// generation check, one snapshot read of every input through the fact reader,
// evaluation by the pack evaluator, core admission of every decision, retract
// of the pack's earlier outputs, and writes of admitted node, edge, and
// node_properties intents through the generic Neo4j writers. A pack never
// writes the graph directly and never touches a node's primary provenance:
// node_properties runs under a mandatory provenance prefix.
//
// RegisterDomains feeds each pack's domain and lane into the reducer catalog,
// so a new pack needs no edit to the Go domain, lane, or registry tables. The
// deploy side is separate: the domain must also be added to the matching lane's
// domains in the Helm values or deploy overlay (ESHU_REDUCER_CLAIM_DOMAINS),
// which the Helm parity test checks against CanonicalWorkerLanes().
package rulepack
