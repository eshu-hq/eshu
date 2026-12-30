// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/s3/logging"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/security/group"
)

type stubS3LogsToEdgeWriter struct{ id int }

func (stubS3LogsToEdgeWriter) WriteS3LogsToEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubS3LogsToEdgeWriter) RetractS3LogsToEdges(context.Context, []string, string, string) error {
	return nil
}

type stubUnifiedLogsToWriter struct{ id int }

func (stubUnifiedLogsToWriter) WriteUnifiedLogsToEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubUnifiedLogsToWriter) RetractUnifiedLogsToEdges(context.Context, []string, string, string) error {
	return nil
}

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

func TestImplementedDefaultDomainDefinitionsWiresLateralAndUnifiedLogsWriters(t *testing.T) {
	t.Parallel()

	loader := &stubFactLoader{}
	s3Writer := &stubS3LogsToEdgeWriter{id: 1}
	unifiedWriter := &stubUnifiedLogsToWriter{id: 2}
	sgWriter := &stubSGReachabilityWriter{id: 3}
	lateralWriter := &stubVPCLateralReachabilityWriter{id: 4}

	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                      loader,
		S3LogsToEdgeWriter:              s3Writer,
		UnifiedLogsToWriter:             unifiedWriter,
		SecurityGroupReachabilityWriter: sgWriter,
		VPCLateralReachabilityWriter:    lateralWriter,
		ReadinessLookup:                 readyLookup(true, true),
	})

	var foundS3, foundSG bool
	for _, def := range defs {
		switch def.Domain {
		case reducercontract.DomainS3LogsToMaterialization:
			foundS3 = true
			h, ok := def.Handler.(logging.S3LogsToMaterializationHandler)
			if !ok {
				t.Fatalf("s3_logs_to handler type = %T, want s3logsto.S3LogsToMaterializationHandler", def.Handler)
			}
			if h.EdgeWriter != s3Writer {
				t.Fatal("s3_logs_to handler EdgeWriter was not wired")
			}
			if h.UnifiedWriter != unifiedWriter {
				t.Fatal("s3_logs_to handler UnifiedWriter was not wired")
			}
		case reducercontract.DomainSecurityGroupReachabilityMaterialization:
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
	if !foundS3 {
		t.Fatal("reducercontract.DomainS3LogsToMaterialization not registered")
	}
	if !foundSG {
		t.Fatal("reducercontract.DomainSecurityGroupReachabilityMaterialization not registered")
	}
}

func TestImplementedDefaultDomainDefinitionsAllowsNilPhase2Writers(t *testing.T) {
	t.Parallel()

	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                      &stubFactLoader{},
		S3LogsToEdgeWriter:              &stubS3LogsToEdgeWriter{id: 1},
		SecurityGroupReachabilityWriter: &stubSGReachabilityWriter{id: 2},
	})

	var foundS3, foundSG bool
	for _, def := range defs {
		switch def.Domain {
		case reducercontract.DomainS3LogsToMaterialization:
			foundS3 = true
			h := def.Handler.(logging.S3LogsToMaterializationHandler)
			if h.UnifiedWriter != nil {
				t.Fatalf("expected nil UnifiedWriter when omitted, got %T", h.UnifiedWriter)
			}
		case reducercontract.DomainSecurityGroupReachabilityMaterialization:
			foundSG = true
			h := def.Handler.(group.SecurityGroupReachabilityMaterializationHandler)
			if h.LateralWriter != nil {
				t.Fatalf("expected nil LateralWriter when omitted, got %T", h.LateralWriter)
			}
		}
	}
	if !foundS3 || !foundSG {
		t.Fatalf("expected both Phase 1 domains registered without Phase 2 writers (foundS3=%v foundSG=%v)", foundS3, foundSG)
	}
}
