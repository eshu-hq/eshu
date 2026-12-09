// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Test-only views for the external lockstep test, which cannot live in this
// package: it imports storage/cypher, whose dependency graph reaches back
// into this package through the reducer root.
var (
	NodeLabelsForTest            = nodeLabels
	WorkloadLabelForTest         = workloadLabel
	BridgeTypesForTest           = []string{relBackedBy, relExposedVia, relReadsRemoteSecret, relDeploysFrom, relBindsLiveWorkload}
	CloudResourceLabelForTest    = cloudResourceLabel
	DNSRecordLabelForTest        = dnsRecordLabel
	RepositoryLabelForTest       = repositoryLabel
	WorkloadInstanceLabelForTest = workloadInstanceLabel
	EdgeTypesForTest             = []string{relOwnsWorkload, relRoutesToService, relSelectsPod, relScheduledOn, relMountsPVC, relUsesSecretRef, relMaterializesSecret, relSyncsResource}
)

// FullFixtureForTest returns the every-edge-type fixture generation.
func FullFixtureForTest(t *testing.T) []facts.Envelope { return fullFixture(t) }
