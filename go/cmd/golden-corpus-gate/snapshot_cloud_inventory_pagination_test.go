// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

// TestGoldenSnapshotCloudInventoryPaginationShapes pins where the cloud
// inventory scalar assertions live (issue #13109). The unfiltered shape is
// envelope-only: it must never carry required_json_values, because the
// unfiltered page is the first cloudInventoryReadbackDefaultLimit rows of
// the cloud_resource_uid-ordered identity set, so a single-resource scalar
// pinned there is evicted whenever a lower-sorting row is admitted --
// exactly what #13109's two Azure azure_cloud_resource rows did to the
// gcpcloud demoCustomRole, the corpus's only attributes.stage=GA carrier
// (index 49 -> 51, past LIMIT 50). The stage=GA assertion (#4401) lives on
// provider=gcp&limit=200 instead, where provider scoping plus the maximum
// page size keep every GCP row in one page regardless of other providers'
// uid ordering, and the provider=azure shape is the read-surface proof
// that the azurecloud cassette's canonical azure_cloud_resource facts are
// admitted (they were inert under the unregistered azure_resource kind).
func TestGoldenSnapshotCloudInventoryPaginationShapes(t *testing.T) {
	snap, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatalf("LoadSnapshot() error = %v", err)
	}

	const unfilteredKey = "GET /api/v0/cloud/inventory"
	unfiltered, ok := snap.QueryShapes.HTTP[unfilteredKey]
	if !ok {
		t.Fatalf("query_shapes.http missing %s", unfilteredKey)
	}
	if len(unfiltered.RequiredJSONValues) != 0 {
		t.Fatalf("%s required_json_values = %v, want none: a scalar pinned on the default-limit unfiltered page is hostage to corpus-wide cloud_resource_uid ordering (#13109)", unfilteredKey, unfiltered.RequiredJSONValues)
	}
	for _, field := range []string{"resources", "count"} {
		if !containsString(unfiltered.RequiredResponseFields, field) {
			t.Fatalf("%s missing required response field %q", unfilteredKey, field)
		}
	}
	if unfiltered.ResultsField != "resources" || unfiltered.MinimumResults < 1 {
		t.Fatalf("%s results_field/minimum_results = %q/%d, want resources/>=1", unfilteredKey, unfiltered.ResultsField, unfiltered.MinimumResults)
	}

	const gcpKey = "GET /api/v0/cloud/inventory?provider=gcp&limit=200"
	gcp, ok := snap.QueryShapes.HTTP[gcpKey]
	if !ok {
		t.Fatalf("query_shapes.http missing %s", gcpKey)
	}
	for path, want := range map[string]any{
		"resources[].provider":         "gcp",
		"resources[].attributes.stage": "GA",
	} {
		if got := gcp.RequiredJSONValues[path]; got != want {
			t.Fatalf("%s required JSON value %q = %#v, want %#v", gcpKey, path, got, want)
		}
	}
	if gcp.ResultsField != "resources" || gcp.MinimumResults < 1 {
		t.Fatalf("%s results_field/minimum_results = %q/%d, want resources/>=1", gcpKey, gcp.ResultsField, gcp.MinimumResults)
	}

	const azureKey = "GET /api/v0/cloud/inventory?provider=azure"
	azure, ok := snap.QueryShapes.HTTP[azureKey]
	if !ok {
		t.Fatalf("query_shapes.http missing %s", azureKey)
	}
	for path, want := range map[string]any{
		"resources[].provider":      "azure",
		"resources[].resource_type": "microsoft.containerregistry/registries",
	} {
		if got := azure.RequiredJSONValues[path]; got != want {
			t.Fatalf("%s required JSON value %q = %#v, want %#v", azureKey, path, got, want)
		}
	}
	// The azurecloud cassette carries exactly two azure_cloud_resource
	// facts (ACR registry + Container App); a floor of 2 proves both were
	// admitted, not just whichever sorts first.
	if azure.ResultsField != "resources" || azure.MinimumResults < 2 {
		t.Fatalf("%s results_field/minimum_results = %q/%d, want resources/>=2", azureKey, azure.ResultsField, azure.MinimumResults)
	}
}
