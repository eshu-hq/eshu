// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/security/group"
)

type stubSGReachabilityWriter struct{ id int }

func (stubSGReachabilityWriter) WriteSecurityGroupRuleNodes(context.Context, []map[string]any, string) error {
	return nil
}

func (stubSGReachabilityWriter) WriteSecurityGroupSGRuleEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubSGReachabilityWriter) WriteSecurityGroupRuleEndpointEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubSGReachabilityWriter) RetractSecurityGroupReachability(context.Context, []string, string, string) error {
	return nil
}

func (stubSGReachabilityWriter) RetractSecurityGroupReachabilityByUIDs(context.Context, []string, []string, string) error {
	return nil
}

type stubVPCLateralReachabilityWriter struct{ id int }

func (stubVPCLateralReachabilityWriter) WriteVPCLateralReachabilityEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubVPCLateralReachabilityWriter) RetractVPCLateralReachabilityEdges(context.Context, []string, string, string) error {
	return nil
}

func TestImplementedDefaultDomainDefinitionsWiresLateralReachabilityWriter(t *testing.T) {
	t.Parallel()

	loader := &stubFactLoader{}
	sgWriter := &stubSGReachabilityWriter{id: 3}
	lateralWriter := &stubVPCLateralReachabilityWriter{id: 4}

	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                      loader,
		SecurityGroupReachabilityWriter: sgWriter,
		VPCLateralReachabilityWriter:    lateralWriter,
		ReadinessLookup:                 readyLookup(true, true),
	})

	var foundSG bool
	for _, def := range defs {
		if def.Domain == reducercontract.DomainSecurityGroupReachabilityMaterialization {
			foundSG = true
			h, ok := def.Handler.(group.SecurityGroupReachabilityMaterializationHandler)
			if !ok {
				t.Fatalf("security_group_reachability handler type = %T, want secgroup.SecurityGroupReachabilityMaterializationHandler", def.Handler)
			}
			if h.Writer != sgWriter {
				t.Fatal("security_group_reachability handler Writer was not wired")
			}
			if h.LateralWriter != lateralWriter {
				t.Fatal("security_group_reachability handler LateralWriter was not wired")
			}
		}
	}
	if !foundSG {
		t.Fatal("reducercontract.DomainSecurityGroupReachabilityMaterialization not registered")
	}
}

func TestImplementedDefaultDomainDefinitionsAllowsNilLateralPhase2Writer(t *testing.T) {
	t.Parallel()

	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                      &stubFactLoader{},
		SecurityGroupReachabilityWriter: &stubSGReachabilityWriter{id: 2},
	})

	var foundSG bool
	for _, def := range defs {
		if def.Domain == reducercontract.DomainSecurityGroupReachabilityMaterialization {
			foundSG = true
			h := def.Handler.(group.SecurityGroupReachabilityMaterializationHandler)
			if h.LateralWriter != nil {
				t.Fatalf("expected nil LateralWriter when omitted, got %T", h.LateralWriter)
			}
		}
	}
	if !foundSG {
		t.Fatal("expected Phase 1 security_group_reachability domain registered without Phase 2 writer")
	}
}
