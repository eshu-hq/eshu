// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owner

import (
	"context"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

const familyGenericNodeProperty = "generic_node_property"

type genericNodePropertyTarget interface {
	WriteNodePropertiesCounted(ctx context.Context, spec generic.NodePropertyWriteSpec, rows []map[string]any, prov generic.Provenance) (int64, error)
	RetractNodeProperties(ctx context.Context, spec generic.NodePropertyRetractSpec) error
}

// GenericNodePropertyLockedWriter wraps GenericNodePropertyWriter so uid-keyed
// node_properties mutations (such as EC2 block-device KMS posture on
// :CloudResource nodes) serialize under LockOnlyGate's per-uid advisory locks
// against concurrent Gate-resolved base-property writes on the same uid
// (#5062). Writes whose IdentityKeys do not include "uid" and scope-fenced
// RetractNodeProperties calls forward unwrapped to the underlying writer.
type GenericNodePropertyLockedWriter struct {
	gate   *LockOnlyGate
	target genericNodePropertyTarget
}

// NewGenericNodePropertyLockedWriter gates uid-keyed WriteNodePropertiesCounted
// calls on gate's per-uid advisory lock while forwarding non-uid property
// writes and scope-targeted retractions unchanged.
func NewGenericNodePropertyLockedWriter(gate *LockOnlyGate, target genericNodePropertyTarget) *GenericNodePropertyLockedWriter {
	return &GenericNodePropertyLockedWriter{gate: gate, target: target}
}

// WriteNodePropertiesCounted acquires per-uid advisory locks for uid-keyed
// property specs, delegates each chunk to the underlying counted writer, and
// returns the summed matched-row count across chunks.
func (w *GenericNodePropertyLockedWriter) WriteNodePropertiesCounted(
	ctx context.Context,
	spec generic.NodePropertyWriteSpec,
	rows []map[string]any,
	prov generic.Provenance,
) (int64, error) {
	if len(rows) == 0 || !slices.Contains(spec.IdentityKeys, "uid") {
		n, err := w.target.WriteNodePropertiesCounted(ctx, spec, rows, prov)
		if err != nil {
			return 0, fmt.Errorf("graphowner: generic node property write: %w", err)
		}
		return n, nil
	}

	var total int64
	if err := w.gate.WriteLockedRows(ctx, familyGenericNodeProperty, rows, func(ctx context.Context, chunk []map[string]any) error {
		n, err := w.target.WriteNodePropertiesCounted(ctx, spec, chunk, prov)
		if err != nil {
			return fmt.Errorf("write generic node property chunk: %w", err)
		}
		total += n
		return nil
	}); err != nil {
		return 0, fmt.Errorf("graphowner: generic node property write: %w", err)
	}
	return total, nil
}

// RetractNodeProperties forwards scope-fenced property retraction unchanged;
// see the LockOnlyGate doc comment for why scope retracts are not lock-gated.
func (w *GenericNodePropertyLockedWriter) RetractNodeProperties(ctx context.Context, spec generic.NodePropertyRetractSpec) error {
	if err := w.target.RetractNodeProperties(ctx, spec); err != nil {
		return fmt.Errorf("graphowner: generic node property retract: %w", err)
	}
	return nil
}
