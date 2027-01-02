// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/truth"
)

const (
	// ProducerID is the manifest id. The host stamps every write with
	// evidence_source "reducer/plugin/" + ProducerID.
	ProducerID = "dev.eshu.pilot.iam-role-chain"
	// ClaimDomain is the claim domain the host runs this plugin under. It is
	// not a built-in reducer domain.
	ClaimDomain = "iam_role_chain_closure"
	// EdgeType is the core relationship type the plugin proposes. The pack
	// writes one-hop CAN_ASSUME; the host keys every plugin edge on its own
	// writer_key, so both writers' edges on one pair coexist.
	EdgeType = "CAN_ASSUME"
	// NodeLabel is the core label of both edge endpoints.
	NodeLabel = "CloudResource"
	// Mechanism is stamped on every edge so a role chain stays
	// distinguishable from a direct one-hop trust.
	Mechanism = "role_chain"
	// Confidence maps to the derived truth level in the host.
	Confidence = 0.9
)

// ErrIntentQuotaExceeded means the closure needs more intents than the claim
// quota allows. The plugin refuses the claim rather than emit a partial set.
var ErrIntentQuotaExceeded = errors.New("role chain closure exceeds max_intents_per_claim")

// Reduce is the pure reducer: one request in, the intents it proposes out.
// It upserts every pair whose shortest live chain takes two or more hops, and
// retracts every pair the full fact set (tombstones included) reaches at any
// hop that it does not upsert, so a pair that shrank to one hop or lost its
// chain is withdrawn. Output depends only on the fact set, never on fact
// order. A chain past MaxHops or an intent count past the quota fails closed.
func Reduce(ctx context.Context, req reducer.Request) ([]reducer.Intent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit := req.Quotas.MaxIntentsPerClaim
	liveGraph := buildGraph(req.Facts, true)
	live, err := reach(ctx, liveGraph, limit, true)
	if err != nil {
		return nil, err
	}
	ever, err := reach(ctx, buildGraph(req.Facts, false), limit, false)
	if err != nil {
		return nil, err
	}

	var out []reducer.Intent
	emitted := map[string]bool{}
	for _, key := range sortedKeys(live) {
		c := live[key]
		if c.hops() < 2 {
			continue
		}
		emitted[key] = true
		out = append(out, upsertIntent(c, liveGraph.nodes[c.From].Kind))
	}
	for _, key := range sortedKeys(ever) {
		if !emitted[key] {
			out = append(out, retractIntent(ever[key]))
		}
	}
	if len(out) > limit {
		return nil, fmt.Errorf("%w: %d intents, limit %d", ErrIntentQuotaExceeded, len(out), limit)
	}
	return out, nil
}

func sortedKeys(m map[string]chain) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func assertion(op reducer.Op, c chain) reducer.Assertion {
	return reducer.Assertion{
		Op:             op,
		IdempotencyKey: "role-chain/" + string(op) + ":" + c.From + ":" + c.To,
		RetractionKey:  "role-chain:" + c.From + ":" + c.To,
		TruthLayer:     truth.LayerCanonicalAsset,
		Confidence:     Confidence,
		Provenance: truth.Provenance{
			Basis:     truth.ProvenanceBasisDerived,
			Source:    ProducerID,
			Rationale: "transitive closure of trust Allow assume statements between scanned IAM principals",
		},
	}
}

func endpoint(uid string) reducer.NodeRef {
	return reducer.NodeRef{Label: NodeLabel, Identity: map[string]string{"uid": uid}}
}

func upsertIntent(c chain, sourceKind string) reducer.EdgeIntent {
	via := make([]any, 0, len(c.Via))
	for _, uid := range c.Via {
		via = append(via, uid)
	}
	return reducer.EdgeIntent{
		Assertion: assertion(reducer.OpUpsert, c),
		RelType:   EdgeType,
		From:      endpoint(c.From),
		To:        endpoint(c.To),
		Properties: map[string]any{
			"mechanism":             Mechanism,
			"hop_count":             c.hops(),
			"via":                   via,
			"source_principal_kind": sourceKind,
		},
	}
}

func retractIntent(c chain) reducer.EdgeIntent {
	return reducer.EdgeIntent{
		Assertion: assertion(reducer.OpRetract, c),
		RelType:   EdgeType,
		From:      endpoint(c.From),
		To:        endpoint(c.To),
	}
}
