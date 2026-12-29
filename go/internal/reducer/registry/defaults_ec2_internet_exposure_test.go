// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	toxiccombo "github.com/eshu-hq/eshu/go/internal/reducer/toxic/combo"
)

// stubEC2InternetExposureNodeWriter is a minimal root-side fake satisfying
// internetexposure.EC2InternetExposureNodeWriter. This wiring test only proves
// the writer identity was threaded through to the handler, never exercising
// its methods, so it does not need the family's recording behavior -- and Go
// test files cannot share an unexported test type
// (recordingEC2InternetExposureNodeWriter) across the
// reducer/internetexposure package boundary (issue #6061).
// The id field is load-bearing: a zero-size struct compares equal to every
// other instance of itself, so an identity assertion over a struct{} value
// passes even when a DIFFERENT writer reaches the handler. A pointer to an
// empty struct is not sufficient either -- Go permits distinct zero-size
// allocations to share an address -- so the field is what makes the
// comparison sound rather than lucky.
type stubEC2InternetExposureNodeWriter struct{ id int }

func (stubEC2InternetExposureNodeWriter) WriteEC2InternetExposureNodes(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubEC2InternetExposureNodeWriter) RetractEC2InternetExposureNodes(context.Context, []string, string, string) error {
	return nil
}

func TestImplementedDefaultDomainDefinitionsOmitsEC2InternetExposureWithoutNodeWriter(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader: &stubFactLoader{},
	})
	for _, def := range definitions {
		if def.Domain == reducercontract.DomainEC2InternetExposureMaterialization {
			t.Fatalf("ec2_internet_exposure_materialization registered without node writer; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsIncludesEC2InternetExposureWhenWired(t *testing.T) {
	t.Parallel()

	loader := &stubFactLoader{}
	writer := &stubEC2InternetExposureNodeWriter{id: 1}
	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                    loader,
		EC2InternetExposureNodeWriter: writer,
		ReadinessLookup:               readyLookup(true, true),
	})
	found := false
	for _, def := range definitions {
		if def.Domain != reducercontract.DomainEC2InternetExposureMaterialization {
			continue
		}
		found = true
		handler, ok := def.Handler.(internetexposure.EC2InternetExposureMaterializationHandler)
		if !ok {
			t.Fatalf("ec2_internet_exposure_materialization handler type = %T, want internetexposure.EC2InternetExposureMaterializationHandler", def.Handler)
		}
		if handler.FactLoader != loader {
			t.Fatal("ec2_internet_exposure_materialization handler FactLoader was not wired")
		}
		if handler.NodeWriter != writer {
			t.Fatal("ec2_internet_exposure_materialization handler NodeWriter was not wired")
		}
		if handler.ReadinessLookup == nil {
			t.Fatal("ec2_internet_exposure_materialization handler ReadinessLookup was not wired")
		}
		if !def.Ownership.CanonicalWrite {
			t.Fatal("ec2_internet_exposure_materialization must declare CanonicalWrite ownership")
		}
	}
	if !found {
		t.Fatal("ec2_internet_exposure_materialization not registered after wiring loader+node writer")
	}
}

type stubIndirectExposureWriter struct{ id int }

func (stubIndirectExposureWriter) WriteIndirectExposureEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubIndirectExposureWriter) RetractIndirectExposureEdges(context.Context, []string, string, string) error {
	return nil
}

func (stubIndirectExposureWriter) RetractScopeIndirectExposureEdges(context.Context, []string, string, string) error {
	return nil
}

func (stubIndirectExposureWriter) WriteIndirectExposureNodes(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubIndirectExposureWriter) RetractIndirectExposureNodes(context.Context, []string, string, string) error {
	return nil
}

func (stubIndirectExposureWriter) RetractScopeIndirectExposureNodes(context.Context, []string, string, string) error {
	return nil
}

type stubIAMBroadGrantWriter struct{ id int }

func (stubIAMBroadGrantWriter) WriteIAMBroadGrants(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubIAMBroadGrantWriter) RetractIAMBroadGrants(context.Context, []string, string, string) error {
	return nil
}

func (stubIAMBroadGrantWriter) RetractScopeIAMBroadGrants(context.Context, []string, string, string) error {
	return nil
}

type stubCloudResourceEdgeWriter struct{}

func (stubCloudResourceEdgeWriter) WriteCloudResourceEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubCloudResourceEdgeWriter) RetractCloudResourceEdges(context.Context, []string, string, string) error {
	return nil
}

func (stubCloudResourceEdgeWriter) RetractCloudResourceEdgesByUIDs(context.Context, []string, []string, string) error {
	return nil
}

type stubIAMCanPerformWriter struct{}

func (stubIAMCanPerformWriter) WriteIAMCanPerformEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubIAMCanPerformWriter) RetractIAMCanPerformEdges(context.Context, []string, string, string) error {
	return nil
}

type stubGlobalExposureTargetLoader struct{ id int }

func (stubGlobalExposureTargetLoader) LoadGlobalExposureTargets(context.Context, string, string) (cloudjoin.GlobalExposureTargetResult, error) {
	return cloudjoin.GlobalExposureTargetResult{}, nil
}

type stubCloudflareWAFLoader struct{ id int }

func (stubCloudflareWAFLoader) LoadCloudflareWAFRulesets(context.Context) (cloudjoin.CloudflareWAFRulesetResult, error) {
	return cloudjoin.CloudflareWAFRulesetResult{}, nil
}

type stubToxicCombinationWriter struct{ id int }

func (stubToxicCombinationWriter) ReadHostRiskSignals(context.Context, []string) ([]toxiccombo.HostRiskInput, error) {
	return nil, nil
}

func (stubToxicCombinationWriter) WriteToxicCombinationFindings(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubToxicCombinationWriter) RetractToxicCombinationFindings(context.Context, []string, string, string) error {
	return nil
}

func (stubToxicCombinationWriter) RetractScopeToxicCombinationFindings(context.Context, []string, string) error {
	return nil
}

func TestImplementedDefaultDomainDefinitionsWiresIndirectExposureAndIAMBroadGrantWriters(t *testing.T) {
	t.Parallel()

	indirectWriter := &stubIndirectExposureWriter{id: 1}
	broadWriter := &stubIAMBroadGrantWriter{id: 2}
	globalLoader := &stubGlobalExposureTargetLoader{id: 3}
	cfLoader := &stubCloudflareWAFLoader{id: 4}
	toxicWriter := &stubToxicCombinationWriter{id: 5}
	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:              &stubFactLoader{},
		CloudResourceEdgeWriter: stubCloudResourceEdgeWriter{},
		IndirectExposureWriter:  indirectWriter,
		ToxicCombinationWriter:  toxicWriter,
		IAMCanPerformEdgeWriter: stubIAMCanPerformWriter{},
		IAMBroadGrantWriter:     broadWriter,
		CrossScopeHandlers: CrossScopeHandlers{
			GlobalExposureTargets: globalLoader,
			CloudflareWAF:         cfLoader,
		},
	})
	byDomain := unwiredByDomain(defs)

	awsRel, ok := byDomain[reducercontract.DomainAWSRelationshipMaterialization].Handler.(reducercloud.AWSRelationshipMaterializationHandler)
	if !ok {
		t.Fatalf("reducercontract.DomainAWSRelationshipMaterialization handler type = %T, want reducercloud.AWSRelationshipMaterializationHandler", byDomain[reducercontract.DomainAWSRelationshipMaterialization].Handler)
	}
	if awsRel.IndirectExposureWriter != indirectWriter {
		t.Fatal("reducercloud.AWSRelationshipMaterializationHandler IndirectExposureWriter was not wired")
	}
	if awsRel.ToxicCombinationWriter != toxicWriter {
		t.Fatal("reducercloud.AWSRelationshipMaterializationHandler ToxicCombinationWriter was not wired")
	}
	if awsRel.GlobalExposureTargets != globalLoader {
		t.Fatal("reducercloud.AWSRelationshipMaterializationHandler GlobalExposureTargets was not wired")
	}
	if awsRel.CloudflareWAF != cfLoader {
		t.Fatal("reducercloud.AWSRelationshipMaterializationHandler CloudflareWAF was not wired")
	}

	iamPerform, ok := byDomain[reducercontract.DomainIAMCanPerformMaterialization].Handler.(iamcan.IAMCanPerformMaterializationHandler)
	if !ok {
		t.Fatalf("reducercontract.DomainIAMCanPerformMaterialization handler type = %T, want iamcan.IAMCanPerformMaterializationHandler", byDomain[reducercontract.DomainIAMCanPerformMaterialization].Handler)
	}
	if iamPerform.BroadGrantWriter != broadWriter {
		t.Fatal("IAMCanPerformMaterializationHandler BroadGrantWriter was not wired")
	}
}
