// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/truth"
)

func assertion(key string, op reducer.Op, confidence float64) reducer.Assertion {
	return reducer.Assertion{
		Op:             op,
		IdempotencyKey: key,
		RetractionKey:  "retract/" + key,
		TruthLayer:     truth.LayerCanonicalAsset,
		Confidence:     confidence,
		Provenance:     truth.Provenance{Basis: truth.ProvenanceBasisDerived, Rationale: "joined on name"},
	}
}

func workloadNode(key, id string) reducer.NodeIntent {
	return reducer.NodeIntent{
		Assertion:  assertion(key, reducer.OpUpsert, 0.9),
		Label:      "Workload",
		Identity:   map[string]string{"id": id},
		Properties: map[string]any{"tier": "gold"},
	}
}

func workloadRetract(key, id string) reducer.NodeIntent {
	n := workloadNode(key, id)
	n.Op = reducer.OpRetract
	n.Properties = nil
	return n
}

func dependsEdge(key, from, to string) reducer.EdgeIntent {
	return reducer.EdgeIntent{
		Assertion: assertion(key, reducer.OpUpsert, 0.9),
		RelType:   "DEPENDS_ON",
		From:      reducer.NodeRef{Label: "Workload", Identity: map[string]string{"id": from}},
		To:        reducer.NodeRef{Label: "Workload", Identity: map[string]string{"id": to}},
	}
}

func dependsRetract(key, from, to string) reducer.EdgeIntent {
	e := dependsEdge(key, from, to)
	e.Op = reducer.OpRetract
	return e
}

func namespacedNode(key, id string) reducer.NodeIntent {
	return reducer.NodeIntent{
		Assertion: assertion(key, reducer.OpUpsert, 0.9),
		Label:     "dev_acme_widgets_Widget",
		Identity:  map[string]string{"id": id},
	}
}

func staleFinding(key, id string) reducer.FindingIntent {
	return reducer.FindingIntent{
		Assertion: assertion(key, reducer.OpUpsert, 0.9),
		Kind:      "dev.acme.widgets.stale",
		Subject:   reducer.NodeRef{Label: "Workload", Identity: map[string]string{"id": id}},
		Severity:  reducer.SeverityLow,
	}
}
