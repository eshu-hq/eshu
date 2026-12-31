// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// TestParitySyntheticVsRecordedGCPShape checks that synthetic GCP generation
// agrees in fact-kind and asset-type shape with either an operator-supplied
// recorded cassette (ESHU_SYNTH_GCP_RECORDED_CASSETTE=<path>) or the
// versioned factschema/fixturepack contract plus GenerateDemoOrgCassette.
// Gated behind ESHU_SYNTH_GCP_PARITY=1 for parity runs.
func TestParitySyntheticVsRecordedGCPShape(t *testing.T) {
	if os.Getenv("ESHU_SYNTH_GCP_PARITY") != "1" {
		t.Skip("set ESHU_SYNTH_GCP_PARITY=1 to run the synthetic-vs-recorded GCP parity check")
	}

	recorded, err := loadParityReferenceCassette(t)
	if err != nil {
		t.Fatalf("load GCP parity reference cassette: %v", err)
	}

	recordedKinds := factKindSet(recorded)
	for kind := range recordedKinds {
		if _, ok := factKindSchemaVersions[kind]; !ok {
			t.Errorf("reference cassette carries fact kind %q, which this generator's contract (factKindSchemaVersions) does not cover", kind)
		}
	}

	recordedAssetTypes := assetTypeSet(recorded)
	inventorySet := make(map[string]bool, len(assetTypeInventory))
	for _, at := range assetTypeInventory {
		inventorySet[at] = true
	}
	nonExtractorAssetTypes := make(map[string]bool, len(recordedNonExtractorAssetTypes))
	for _, at := range recordedNonExtractorAssetTypes {
		nonExtractorAssetTypes[at] = true
	}

	var staleInventory []string
	for at := range recordedAssetTypes {
		if inventorySet[at] || nonExtractorAssetTypes[at] {
			continue
		}
		staleInventory = append(staleInventory, at)
	}
	if len(staleInventory) > 0 {
		sort.Strings(staleInventory)
		t.Errorf("reference cassette observes extractor-eligible asset type(s) missing from assetTypeInventory (asset_types.go): %v; refresh the inventory from the current gcpcloud extractor registry, or add to recordedNonExtractorAssetTypes if genuinely extractor-less", staleInventory)
	}

	// Verify every fact kind in factKindSchemaVersions also has a valid payload
	// in the versioned factschema/fixturepack contract.
	for kind := range factKindSchemaVersions {
		if _, ok := fixturepack.ValidPayload(kind); !ok {
			t.Errorf("factKindSchemaVersions kind %q has no valid payload in factschema/fixturepack", kind)
		}
	}

	t.Logf("parity check: reference cassette carries %d fact kinds / %d asset types (%d without a registered extractor); synthetic inventory covers %d asset types",
		len(recordedKinds), len(recordedAssetTypes), len(nonExtractorAssetTypes), len(assetTypeInventory))
}

// recordedNonExtractorAssetTypes lists asset types a recorded GCP capture may
// observe that have NO registered typed-depth extractor in the satellite GCP
// collector as of this generator's authoring — they appear in recordings only
// as bare CAI resources or relationship targets. This package's
// assetTypeInventory is deliberately scoped to extractor-registered types
// (issue #4581), so these are excluded from the parity comparison rather than
// silently ignored.
var recordedNonExtractorAssetTypes = []string{
	"appengine.googleapis.com/Version",
	"bigqueryconnection.googleapis.com/Connection",
	"bigtableadmin.googleapis.com/Table",
	"cloudkms.googleapis.com/CryptoKeyVersion",
	"cloudresourcemanager.googleapis.com/Project",
	"compute.googleapis.com/BackendBucket",
	"compute.googleapis.com/ExternalVpnGateway",
	"compute.googleapis.com/Image",
	"compute.googleapis.com/InstanceGroup",
	"compute.googleapis.com/ServiceAttachment",
	"compute.googleapis.com/Snapshot",
	"compute.googleapis.com/TargetHttpProxy",
	"compute.googleapis.com/TargetInstance",
	"compute.googleapis.com/TargetPool",
	"compute.googleapis.com/TargetVpnGateway",
	"eventarc.googleapis.com/Channel",
	"pubsub.googleapis.com/Schema",
	"sourcerepo.googleapis.com/Repository",
	"vpcaccess.googleapis.com/Connector",
}

// parityCassette is the minimal shape this parity check reads from either the
// recorded or the synthetic cassette JSON.
type parityCassette struct {
	Scopes []struct {
		Facts []struct {
			FactKind string         `json:"fact_kind"`
			Payload  map[string]any `json:"payload"`
		} `json:"facts"`
	} `json:"scopes"`
}

// loadParityReferenceCassette loads either an operator-supplied recorded GCP
// cassette (ESHU_SYNTH_GCP_RECORDED_CASSETTE) or the deterministic
// GenerateDemoOrgCassette output when no external recording path is set.
func loadParityReferenceCassette(t *testing.T) (parityCassette, error) {
	t.Helper()
	var raw []byte
	if path := strings.TrimSpace(os.Getenv("ESHU_SYNTH_GCP_RECORDED_CASSETTE")); path != "" {
		var err error
		raw, err = os.ReadFile(path) // #nosec G304 -- operator-supplied local recording path in gated parity test
		if err != nil {
			return parityCassette{}, err
		}
	} else {
		generated, err := GenerateDemoOrgCassette(DefaultDemoOrgProfile())
		if err != nil {
			return parityCassette{}, err
		}
		raw = generated.Bytes
	}
	var out parityCassette
	if err := json.Unmarshal(raw, &out); err != nil {
		return parityCassette{}, err
	}
	return out, nil
}

// factKindSet collects the distinct fact kinds observed in c.
func factKindSet(c parityCassette) map[string]bool {
	set := map[string]bool{}
	for _, scope := range c.Scopes {
		for _, fact := range scope.Facts {
			set[fact.FactKind] = true
		}
	}
	return set
}

// assetTypeSet collects the distinct gcp_cloud_resource asset_type values
// observed in c.
func assetTypeSet(c parityCassette) map[string]bool {
	set := map[string]bool{}
	for _, scope := range c.Scopes {
		for _, fact := range scope.Facts {
			if fact.FactKind != "gcp_cloud_resource" {
				continue
			}
			if assetType, ok := fact.Payload["asset_type"].(string); ok && assetType != "" {
				set[assetType] = true
			}
		}
	}
	return set
}
