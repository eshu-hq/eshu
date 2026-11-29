// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// sbomProbes drives the SBOM and attestation attachment list and aggregates. A
// repository, workload or service anchor makes the store run a second
// missing-evidence statement that reads the container image identity supports,
// so each capability is probed with a digest anchor (no second read) and with
// each anchor that triggers it. The empty list page also asks the collector
// readiness probe.
func sbomProbes() []probe {
	const list = "supply_chain.sbom_attestation_attachments.list"
	const aggregate = "supply_chain.sbom_attestation_attachments.aggregate"
	listRun := func(filter supplychain.SBOMAttestationAttachmentFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			filter.Limit = 10
			_, _ = query.NewPostgresSBOMAttestationAttachmentStoreWithReadStore(recorder).
				ListSBOMAttestationAttachments(ctx, filter)
		}
	}
	aggregateRun := func(filter supplychain.SBOMAttestationAttachmentAggregateFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			store := query.NewPostgresSBOMAttestationAttachmentAggregateStoreWithReadStore(recorder)
			_, _ = store.CountSBOMAttestationAttachments(ctx, filter)
			for _, dimension := range []supplychain.SBOMAttestationAttachmentInventoryDimension{
				supplychain.SBOMAttestationAttachmentInventoryByAttachmentStatus,
				supplychain.SBOMAttestationAttachmentInventoryBySubjectDigest,
				supplychain.SBOMAttestationAttachmentInventoryByArtifactKind,
			} {
				_, _ = store.SBOMAttestationAttachmentInventory(ctx, filter, dimension, 10, 0)
			}
		}
	}
	granted := []string{"repository:r"}
	return []probe{
		{list, "subject digest anchored", listRun(supplychain.SBOMAttestationAttachmentFilter{SubjectDigest: "sha256:d"})},
		{list, "repository anchored, missing evidence", listRun(supplychain.SBOMAttestationAttachmentFilter{RepositoryID: "repository:r"})},
		{list, "workload anchored, granted, missing evidence", listRun(supplychain.SBOMAttestationAttachmentFilter{
			WorkloadID: "workload:w", AllowedSourceRepositoryIDs: granted, AttachmentStatus: "attached", ArtifactKind: "sbom", AfterAttachmentID: "a0",
		})},
		{list, "service anchored, missing evidence", listRun(supplychain.SBOMAttestationAttachmentFilter{ServiceID: "service:s"})},
		{list, "empty page, collector readiness", func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = query.NewPostgresCollectorListReadinessStoreWithReadStore(recorder).
				CollectorConfigured(ctx, scope.CollectorSBOMAttestation)
		}},
		{aggregate, "digest anchored", aggregateRun(supplychain.SBOMAttestationAttachmentAggregateFilter{SubjectDigest: "sha256:d"})},
		{aggregate, "repository anchored, granted, missing evidence", aggregateRun(supplychain.SBOMAttestationAttachmentAggregateFilter{
			RepositoryID: "repository:r", AllowedSourceRepositoryIDs: granted,
		})},
		{aggregate, "workload and service anchored, missing evidence", aggregateRun(supplychain.SBOMAttestationAttachmentAggregateFilter{
			WorkloadID: "workload:w", ServiceID: "service:s",
		})},
	}
}
