// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
)

// NodesNotReadyError defers a rule-pack intent whose readiness phase has not
// been published. It self-classifies with the ONE shared
// readiness.RulePackNodesNotReadyFailureClass, which is enrolled once in the
// reducer queue's non-counting retry set, and carries the bounded domain and
// missing_phase attributes instead of a per-domain class constant.
type NodesNotReadyError struct {
	Domain       string
	MissingPhase string
	ScopeID      string
	GenerationID string
}

// Error names the domain, the missing phase, and the scope generation.
func (e NodesNotReadyError) Error() string {
	return fmt.Sprintf("rule pack domain %s waits for phase %s on scope %s generation %s",
		e.Domain, e.MissingPhase, e.ScopeID, e.GenerationID)
}

// Retryable is always true: the phase is published by another domain.
func (NodesNotReadyError) Retryable() bool { return true }

// FailureClass returns the shared readiness.RulePackNodesNotReadyFailureClass.
func (NodesNotReadyError) FailureClass() string { return readiness.RulePackNodesNotReadyFailureClass }

// IntentCollisionFailureClass is the durable failure_class of a pack whose
// decisions produced one intent identity with different content.
const IntentCollisionFailureClass = "rule_pack_intent_collision"

// IntentCollisionError reports a pack authoring defect the evaluator refused.
// It is terminal: rerunning the same pack over the same facts collides again,
// and writing either side would silently choose a winner.
type IntentCollisionError struct {
	Domain string
	Pack   string
	Err    error
}

// Error names the domain and pack and wraps the evaluator cause.
func (e *IntentCollisionError) Error() string {
	return fmt.Sprintf("rule pack %s (domain %s): %v", e.Pack, e.Domain, e.Err)
}

// Unwrap exposes evaluator.ErrIntentCollision to errors.Is.
func (e *IntentCollisionError) Unwrap() error { return e.Err }

// Retryable is false.
func (*IntentCollisionError) Retryable() bool { return false }

// FailureClass returns IntentCollisionFailureClass.
func (*IntentCollisionError) FailureClass() string { return IntentCollisionFailureClass }

var _ error = (*IntentCollisionError)(nil)
