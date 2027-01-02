// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/truth"
)

const (
	// ProducerID is the manifest id. Rename it, and NodeLabel's prefix with it,
	// when you copy the template.
	ProducerID = "dev.eshu.template.reducer"
	// ClaimDomain is the claim domain core runs the plugin under. It must not
	// be a built-in reducer domain.
	ClaimDomain = "template_reducer_inventory"
	// ScopeKind is the claim scope kind the plugin expects.
	ScopeKind = "account"
	// FactKind is the input fact kind the template reads.
	FactKind = "aws_resource"
	// NodeLabel is namespaced under the producer prefix ("." and "-" become
	// "_"), so it needs no grant.
	NodeLabel = "dev_eshu_template_reducer_Resource"
)

// ErrIntentQuotaExceeded means the claim needs more intents than its quota.
// The plugin refuses the claim rather than emit a partial set.
var ErrIntentQuotaExceeded = errors.New("intent count exceeds max_intents_per_claim")

// Reduce upserts one namespaced node per live FactKind fact and retracts the
// node of every key whose facts are all tombstoned. Output is sorted by
// stable key, so it never depends on fact order.
func Reduce(ctx context.Context, req reducer.Request) ([]reducer.Intent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	live := map[string]reducer.Fact{}
	gone := map[string]bool{}
	for _, f := range req.Facts {
		if f.Kind != FactKind || f.StableKey == "" {
			continue
		}
		if f.Tombstone {
			gone[f.StableKey] = true
			continue
		}
		if prev, ok := live[f.StableKey]; !ok || f.ObservedAt.After(prev.ObservedAt) {
			live[f.StableKey] = f
		}
	}
	keys := make([]string, 0, len(live)+len(gone))
	for k := range live {
		keys = append(keys, k)
	}
	for k := range gone {
		if _, ok := live[k]; !ok {
			keys = append(keys, k)
		}
	}
	if limit := req.Quotas.MaxIntentsPerClaim; len(keys) > limit {
		return nil, fmt.Errorf("%w: %d intents, limit %d", ErrIntentQuotaExceeded, len(keys), limit)
	}
	slices.Sort(keys)
	out := make([]reducer.Intent, 0, len(keys))
	for _, key := range keys {
		if f, ok := live[key]; ok {
			out = append(out, node(reducer.OpUpsert, key, properties(f)))
			continue
		}
		out = append(out, node(reducer.OpRetract, key, nil))
	}
	return out, nil
}

func properties(f reducer.Fact) map[string]any {
	props := map[string]any{}
	for _, k := range []string{"account_id", "region", "resource_type"} {
		if v, ok := f.Payload[k].(string); ok && v != "" {
			props[k] = v
		}
	}
	return props
}

func node(op reducer.Op, key string, props map[string]any) reducer.NodeIntent {
	return reducer.NodeIntent{
		Assertion: reducer.Assertion{
			Op:             op,
			IdempotencyKey: "template/" + string(op) + ":" + key,
			RetractionKey:  "template:" + key,
			TruthLayer:     truth.LayerCanonicalAsset,
			Confidence:     0.9,
			Provenance: truth.Provenance{
				Basis:     truth.ProvenanceBasisDerived,
				Source:    ProducerID,
				Rationale: "one node per scanned resource",
			},
		},
		Label:      NodeLabel,
		Identity:   map[string]string{"id": key},
		Properties: props,
	}
}
