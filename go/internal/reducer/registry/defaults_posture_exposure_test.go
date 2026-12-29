// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// stubPostureExposureProjector carries an id so identity assertions cannot pass
// against a different zero-size instance (see stubEC2InternetExposureNodeWriter).
type stubPostureExposureProjector struct {
	id    int
	calls []string
}

func (p *stubPostureExposureProjector) ProjectPostureExposure(_ context.Context, accountID, region string) (cloudposture.ExposureReconcileResult, error) {
	p.calls = append(p.calls, accountID+"|"+region)
	return cloudposture.ExposureReconcileResult{}, nil
}

type stubCloudSecurityFindingGraphWriter struct{ id int }

func (stubCloudSecurityFindingGraphWriter) WriteCloudSecurityFindings(context.Context, []secfinding.Row, string, string) error {
	return nil
}

func (stubCloudSecurityFindingGraphWriter) RetractSourceRecords(context.Context, []string, []string, string, string, []string) error {
	return nil
}

// TestImplementedDefaultDomainDefinitionsWiresPostureExposureProjector proves
// the #12549 projector reaches all three triggers: the EC2 direct exposure
// handler, the Phase 2 indirect exposure commit, and the posture write.
func TestImplementedDefaultDomainDefinitionsWiresPostureExposureProjector(t *testing.T) {
	t.Parallel()

	projector := &stubPostureExposureProjector{id: 1}
	indirectWriter := &stubIndirectExposureWriter{id: 2}
	allowlist := map[string]struct{}{"111111111111": {}}
	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                                 &stubFactLoader{},
		EC2InternetExposureNodeWriter:              &stubEC2InternetExposureNodeWriter{id: 3},
		CloudResourceEdgeWriter:                    stubCloudResourceEdgeWriter{},
		IndirectExposureWriter:                     indirectWriter,
		CloudSecurityFindingGraphWriter:            stubCloudSecurityFindingGraphWriter{id: 4},
		CloudSecurityFindingDelegatedAdminAccounts: allowlist,
		CloudPostureExposureProjector:              projector,
	})
	byDomain := unwiredByDomain(defs)

	ec2, ok := byDomain[reducercontract.DomainEC2InternetExposureMaterialization].Handler.(internetexposure.EC2InternetExposureMaterializationHandler)
	if !ok {
		t.Fatalf("ec2 exposure handler type = %T", byDomain[reducercontract.DomainEC2InternetExposureMaterialization].Handler)
	}
	if ec2.PostureExposureProjector != projector {
		t.Fatal("EC2InternetExposureMaterializationHandler PostureExposureProjector was not wired")
	}

	posture, ok := byDomain[reducercontract.DomainCloudSecurityFindingMaterialization].Handler.(cloudsecurityfinding.Handler)
	if !ok {
		t.Fatalf("cloud security finding handler type = %T", byDomain[reducercontract.DomainCloudSecurityFindingMaterialization].Handler)
	}
	if posture.PostureExposureProjector != projector {
		t.Fatal("cloud security finding Handler PostureExposureProjector was not wired")
	}
	if _, ok := posture.DelegatedAdminAccounts["111111111111"]; !ok || len(posture.DelegatedAdminAccounts) != 1 {
		t.Fatalf("cloud security finding Handler DelegatedAdminAccounts = %v, want {111111111111}", posture.DelegatedAdminAccounts)
	}

	awsRel, ok := byDomain[reducercontract.DomainAWSRelationshipMaterialization].Handler.(reducercloud.AWSRelationshipMaterializationHandler)
	if !ok {
		t.Fatalf("aws relationship handler type = %T", byDomain[reducercontract.DomainAWSRelationshipMaterialization].Handler)
	}
	if err := internetexposure.CommitIndirectExposure(
		context.Background(), awsRel.IndirectExposureWriter, "aws:111111111111:us-east-1:elbv2", "gen-1", false, false,
		internetexposure.IndirectExposureResult{},
	); err != nil {
		t.Fatalf("CommitIndirectExposure() error = %v", err)
	}
	if len(projector.calls) != 1 || projector.calls[0] != "111111111111|us-east-1" {
		t.Fatalf("Phase 2 commit projections = %v, want one (111111111111, us-east-1)", projector.calls)
	}
}
