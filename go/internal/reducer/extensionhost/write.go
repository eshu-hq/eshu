// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"fmt"
)

// counts returns the intents dispatched to a writer and the intents admitted
// but routed to none.
func (p *writePlan) counts() (committed, unrouted int) {
	for _, b := range p.NodeUpserts {
		committed += len(b.Rows)
	}
	for _, b := range p.NodeRetracts {
		committed += len(b.Rows)
	}
	for _, b := range p.EdgeUpserts {
		committed += len(b.Rows)
	}
	for _, b := range p.EdgeRetracts {
		committed += len(b.SourceIDs)
	}
	for _, n := range p.Unrouted {
		unrouted += n
	}
	return committed, unrouted
}

// write dispatches a fully validated plan. Order is fixed: edge retracts, node
// retracts, node upserts, edge upserts, so a retract can never remove what the
// same claim just wrote and an edge always finds its endpoints. Every writer
// call is idempotent, so a failure part-way is safe to retry; it is reported as
// ErrWrite (retryable), never as success.
func (h *Host) write(ctx context.Context, p *writePlan) error {
	for _, b := range p.EdgeRetracts {
		if err := h.cfg.Edges.RetractEdgesBySourceIDs(ctx, b.Spec, b.SourceIDs); err != nil {
			return fmt.Errorf("%w: retract %s edges: %w", ErrWrite, b.Spec.EdgeTypes, err)
		}
	}
	for _, b := range p.NodeRetracts {
		if err := h.cfg.Nodes.RetractNodes(ctx, b.Spec, b.Rows); err != nil {
			return fmt.Errorf("%w: retract %s nodes: %w", ErrWrite, b.Spec.Label, err)
		}
	}
	for _, b := range p.NodeUpserts {
		if err := h.cfg.Nodes.WriteNodes(ctx, b.Spec, b.Rows, b.Prov); err != nil {
			return fmt.Errorf("%w: write %s nodes: %w", ErrWrite, b.Spec.Label, err)
		}
	}
	for _, b := range p.EdgeUpserts {
		if err := h.cfg.Edges.WriteEdges(ctx, b.Spec, b.Rows, b.Prov); err != nil {
			return fmt.Errorf("%w: write %s edges: %w", ErrWrite, b.Spec.EdgeType, err)
		}
	}
	return nil
}
