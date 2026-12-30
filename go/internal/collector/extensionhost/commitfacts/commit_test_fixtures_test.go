// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package commitfacts

import (
	"context"
	"strconv"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// This file owns the commit-plane test fixtures. Each builder mirrors an
// in-tree Source test helper of the same shape (named in its doc comment)
// because the two test packages cannot share helpers without an import
// cycle: commitfacts imports extensionhost, so an extensionhost test that
// imported commitfacts helpers would close the loop. If the in-tree helper
// changes shape, update the mirror here and note both sides in the commit
// message.

// commitTestObservedAt is the fixed clock the handler tests run on.
func commitTestObservedAt() time.Time {
	return time.Date(2026, time.November, 7, 12, 0, 0, 0, time.UTC)
}

// commitTestWorkItem mirrors the in-tree testWorkItem: one claimed scorecard
// item with a short fencing lease.
func commitTestWorkItem() workflow.WorkItem {
	now := commitTestObservedAt()
	return workflow.WorkItem{
		WorkItemID:          "work-scorecard-1",
		RunID:               "run-scorecard",
		CollectorKind:       scope.CollectorKind("repo"),
		CollectorInstanceID: "scorecard-instance",
		SourceSystem:        "git",
		ScopeID:             "repo-eshu",
		TenantID:            "tenant-1",
		WorkspaceID:         "workspace-1",
		SubjectClass:        "repository",
		PolicyRevisionHash:  "policy-hash",
		AcceptanceUnitID:    "acceptance-unit",
		SourceRunID:         "generation-1",
		GenerationID:        "generation-1",
		FairnessKey:         "git:repo-eshu",
		Status:              workflow.WorkItemStatusClaimed,
		AttemptCount:        1,
		CurrentClaimID:      "claim-1",
		CurrentFencingToken: 7,
		CurrentOwnerID:      "worker-1",
		LeaseExpiresAt:      now.Add(2 * time.Minute),
		VisibleAt:           now.Add(-time.Minute),
		LastClaimedAt:       now.Add(-time.Second),
		CreatedAt:           now.Add(-10 * time.Minute),
		UpdatedAt:           now.Add(-time.Second),
	}
}

// commitTestManifest mirrors the in-tree testManifest: the scorecard
// component package the handler tests admit against.
func commitTestManifest() component.Manifest {
	return component.Manifest{
		APIVersion: "eshu.dev/v1alpha1",
		Kind:       "ComponentPackage",
		Metadata: component.Metadata{
			ID:        "dev.eshu.examples.scorecard",
			Name:      "Scorecard",
			Publisher: "eshu",
			Version:   "0.1.0",
		},
		Spec: component.Spec{
			CompatibleCore: ">=0.1.0",
			ComponentType:  component.ComponentTypeCollector,
			CollectorKinds: []string{"repo"},
			Runtime: component.RuntimeContract{
				SDKProtocol: component.CollectorSDKProtocolV1Alpha1,
				Adapter:     component.RuntimeAdapterProcess,
			},
			Artifacts: []component.Artifact{{
				Platform: "darwin/arm64",
				Image:    "ghcr.io/eshu-hq/scorecard@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			}},
			EmittedFacts: []component.FactFamily{{
				Kind:             "dev.eshu.examples.scorecard.check",
				SchemaVersions:   []string{"1.0.0"},
				SourceConfidence: []string{"observed", "inferred"},
			}},
			ConsumerContracts: component.ConsumerContracts{
				Reducer: component.ReducerContract{Phases: []string{"component_scorecard"}},
			},
			Telemetry: component.Telemetry{MetricsPrefix: "eshu_component_scorecard"},
		},
	}
}

// commitTestSDKClaim mirrors the in-tree testSDKClaim: the wire claim for
// an item.
func commitTestSDKClaim(item workflow.WorkItem) sdkcollector.Claim {
	return sdkcollector.Claim{
		ComponentID:   "dev.eshu.examples.scorecard",
		InstanceID:    item.CollectorInstanceID,
		CollectorKind: string(item.CollectorKind),
		SourceSystem:  item.SourceSystem,
		Scope: sdkcollector.Scope{
			ID:   item.ScopeID,
			Kind: string(scope.KindRepository),
		},
		SourceRunID:  item.SourceRunID,
		GenerationID: item.GenerationID,
		WorkItemID:   item.WorkItemID,
		FencingToken: strconv.FormatInt(item.CurrentFencingToken, 10),
		Attempt:      item.AttemptCount,
		Deadline:     item.LeaseExpiresAt,
		ConfigHandle: "cfg-scorecard",
	}
}

// commitBaseResult mirrors the in-tree baseResult: a result envelope in the
// given state with no facts.
func commitBaseResult(item workflow.WorkItem, state sdkcollector.ResultState) sdkcollector.Result {
	return sdkcollector.Result{
		ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha1,
		State:           state,
		Claim:           commitTestSDKClaim(item),
		Generation: sdkcollector.Generation{
			ID:            item.GenerationID,
			ObservedAt:    commitTestObservedAt(),
			FreshnessHint: "snapshot",
		},
	}
}

// commitGrantedCoreKindManifest mirrors the in-tree grantedCoreKindManifest:
// a manifest declaring a core-owned kind plus a live grant covering it.
func commitGrantedCoreKindManifest() (component.Manifest, []component.ProducerGrant) {
	manifest := commitTestManifest()
	manifest.Spec.EmittedFacts[0].Kind = "aws_resource"
	grants := []component.ProducerGrant{{
		ProducerID:     manifest.Metadata.ID,
		Version:        manifest.Metadata.Version,
		Kind:           "aws_resource",
		SchemaVersions: []string{"1.0.0"},
		Scope:          "repo",
		ExpiresAt:      time.Now().Add(time.Hour).UTC(),
	}}
	return manifest, grants
}

// commitGrantedCoreKindResult mirrors the in-tree grantedCoreKindResult: a
// complete result emitting one core-owned fact.
func commitGrantedCoreKindResult(item workflow.WorkItem) sdkcollector.Result {
	fact := commitCapFact(item)
	fact.Kind = "aws_resource"
	fact.SchemaVersion = "1.0.0"
	result := commitBaseResult(item, sdkcollector.ResultComplete)
	result.Facts = []sdkcollector.Fact{fact}
	result.Statuses = []sdkcollector.Status{{
		Class:     sdkcollector.StatusComplete,
		FactCount: 1,
	}}
	return result
}

// commitRecordingRunner mirrors the in-tree recordingRunner: it records the
// requests it receives and replays one canned result.
type commitRecordingRunner struct {
	results []sdkcollector.Result
	result  sdkcollector.Result
	err     error
}

func (r *commitRecordingRunner) RunCollector(_ context.Context, request extensionhost.Request) (sdkcollector.Result, error) {
	if r.err != nil {
		return sdkcollector.Result{}, r.err
	}
	return r.result, nil
}

// commitRecordingStatusRecorder mirrors the in-tree recordingStatusRecorder.
type commitRecordingStatusRecorder struct {
	statuses []extensionhost.StatusRecord
	err      error
}

func (r *commitRecordingStatusRecorder) RecordExtensionStatus(_ context.Context, status extensionhost.StatusRecord) error {
	r.statuses = append(r.statuses, status)
	return r.err
}

// commitTfstateClaim mirrors the in-tree tfstate claim derivation for one
// item: the standard testSDKClaim plumbing with the scope kind resolved
// through the same exported EffectiveExtensionScopeKind mapping the Source
// request builder calls, so the handler sees the identical scope the
// in-tree path derives. The mapping itself stays single-sourced in the
// parent; only the plumbing is mirrored here because the test helper that
// calls it lives in the parent test suite.
func commitTfstateClaim(manifest component.Manifest, item workflow.WorkItem, now time.Time) sdkcollector.Claim {
	claim := commitTestSDKClaimFor(manifest, item)
	claim.Scope.Kind = string(extensionhost.EffectiveExtensionScopeKind(scope.ScopeKind("component"), item.CollectorKind, item.ScopeID))
	claim.Deadline = now.Add(time.Minute)
	claim.ConfigHandle = "cfg-tfstate"
	return claim
}

// commitTestSDKClaimFor is commitTestSDKClaim parameterized by manifest: the
// component id comes from the manifest under test instead of the scorecard
// default.
func commitTestSDKClaimFor(manifest component.Manifest, item workflow.WorkItem) sdkcollector.Claim {
	c := commitTestSDKClaim(item)
	c.ComponentID = manifest.Metadata.ID
	return c
}
