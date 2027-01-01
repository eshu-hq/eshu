// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
)

// TestAttachRulePackHandlersWiresPhasePublisher proves Wave 0B rule packs that
// declare publish_keyspace receive the production graph-projection phase store.
// A pack that publishes security_group_endpoint_uid or security_group_rule_uid
// fails closed when this port is nil, so dropping the assignment would stall
// later reachability edges rather than fail at wiring time.
func TestAttachRulePackHandlersWiresPhasePublisher(t *testing.T) {
	t.Parallel()

	store := phase.NewGraphProjectionPhaseStateStore(nil)
	var h registry.DefaultHandlers
	attachRulePackHandlers(&h, defaultHandlersInput{
		rulePacks:                 []rulepack.CompiledPack{{}},
		graphProjectionStateStore: store,
	})
	if h.RulePackPhasePublisher != store {
		t.Fatalf("RulePackPhasePublisher = %T, want the graphProjectionStateStore passed into attachRulePackHandlers", h.RulePackPhasePublisher)
	}
	if h.RulePacks == nil {
		t.Fatal("RulePacks was not copied onto DefaultHandlers")
	}
}

// TestAttachRulePackHandlersLeavesPhasePublisherUnwiredWithoutPacks proves the
// empty-bundle path stays a no-op: no packs means no rule-pack ports, including
// the phase publisher.
func TestAttachRulePackHandlersLeavesPhasePublisherUnwiredWithoutPacks(t *testing.T) {
	t.Parallel()

	var h registry.DefaultHandlers
	attachRulePackHandlers(&h, defaultHandlersInput{
		graphProjectionStateStore: phase.NewGraphProjectionPhaseStateStore(nil),
	})
	if h.RulePackPhasePublisher != nil {
		t.Fatal("RulePackPhasePublisher wired with no compiled packs")
	}
	if h.RulePacks != nil {
		t.Fatal("RulePacks wired with no compiled packs")
	}
}
