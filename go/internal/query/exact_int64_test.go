// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// scanOnePayloadRow feeds one raw payload column through scanJSONPayload.
func scanOnePayloadRow(t *testing.T, raw []byte) (map[string]any, error) {
	t.Helper()
	rows := &fake.Rows{Data: [][]any{{raw}}}
	if !rows.Next() {
		t.Fatal("fake rows did not advance")
	}
	var dbRows db.Rows = rows
	return scanJSONPayload(dbRows)
}

// TestScanJSONPayloadPreservesExactInt64AndNonNilEmpty proves the
// documentation payload decode keeps >2^53 integers exact, and that an
// empty object still returns a non-nil map: downstream evidence-packet
// shaping writes into the returned map, while the exact decoder returns
// nil for "{}".
func TestScanJSONPayloadPreservesExactInt64AndNonNilEmpty(t *testing.T) {
	t.Parallel()

	payload, err := scanOnePayloadRow(t, []byte(`{"exact_metric":9007199254740993}`))
	if err != nil {
		t.Fatalf("scanJSONPayload() error = %v", err)
	}
	if got, ok := payload["exact_metric"].(int64); !ok || got != 9007199254740993 {
		t.Fatalf("payload[exact_metric] = %T(%v), want int64(9007199254740993)", payload["exact_metric"], payload["exact_metric"])
	}

	empty, err := scanOnePayloadRow(t, []byte(`{}`))
	if err != nil {
		t.Fatalf("scanJSONPayload({}) error = %v", err)
	}
	if empty == nil {
		t.Fatal("scanJSONPayload({}) = nil map, want non-nil empty map")
	}
	empty["written"] = true // must not panic: callers mutate the map.
}

// TestDecodeSBOMAttachmentPreservesExactInt64 proves canonical_writes above
// 2^53 stays exact through IntVal instead of rounding through float64.
func TestDecodeSBOMAttachmentPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantWrites = 9007199254740993
	row, err := decodeSBOMAttestationAttachmentRow("fact-1", "reported", []byte(`{"canonical_writes":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeSBOMAttestationAttachmentRow() error = %v", err)
	}
	if row.CanonicalWrites != wantWrites {
		t.Fatalf("CanonicalWrites = %d, want %d", row.CanonicalWrites, wantWrites)
	}
}

// TestDecodeContainerImageIdentityPreservesExactInt64 proves a numeric
// digest above 2^53 renders exactly through StringVal instead of the
// float64 scientific form a plain json.Unmarshal produces.
func TestDecodeContainerImageIdentityPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeContainerImageIdentityRow("fact-1", "reported", []byte(`{"digest":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeContainerImageIdentityRow() error = %v", err)
	}
	if row.Digest != "9007199254740993" {
		t.Fatalf("Digest = %q, want %q", row.Digest, "9007199254740993")
	}
}

// TestCloudInventoryResourceViewPreservesInt64Attributes proves integer
// provider attributes survive the bounded attribute projection after the
// exact payload decode: the decoder yields int64 for every integral JSON
// number, so a projector that only admits float64 would silently drop
// small counts (12) and exact >2^53 values alike.
func TestCloudInventoryResourceViewPreservesInt64Attributes(t *testing.T) {
	t.Parallel()

	envelope, err := scanOnePayloadRow(t, []byte(`{
		"generation_id":"gen-1",
		"payload":{
			"cloud_resource_uid":"uid-1",
			"provider":"aws",
			"resource_type":"aws_ec2_instance",
			"attributes":{"small_count":12,"exact_count":9007199254740993,"ratio":1.5}
		}
	}`))
	if err != nil {
		t.Fatalf("scanJSONPayload() error = %v", err)
	}
	view := cloudInventoryResourceView(envelope)
	attrs, ok := view["attributes"].(map[string]any)
	if !ok {
		t.Fatalf("view[attributes] = %T(%v), want projected attributes map", view["attributes"], view["attributes"])
	}
	if got, ok := attrs["small_count"].(int64); !ok || got != 12 {
		t.Fatalf("attributes[small_count] = %T(%v), want int64(12)", attrs["small_count"], attrs["small_count"])
	}
	if got, ok := attrs["exact_count"].(int64); !ok || got != 9007199254740993 {
		t.Fatalf("attributes[exact_count] = %T(%v), want int64(9007199254740993)", attrs["exact_count"], attrs["exact_count"])
	}
	if got, ok := attrs["ratio"].(float64); !ok || got != 1.5 {
		t.Fatalf("attributes[ratio] = %T(%v), want float64(1.5)", attrs["ratio"], attrs["ratio"])
	}
}

// TestCloudInventoryAttributesAdmitsGoInt proves an in-memory Go int
// attribute (the shape a hand-built payload map carries) is projected
// next to the decoded int64 shape instead of being dropped.
func TestCloudInventoryAttributesAdmitsGoInt(t *testing.T) {
	t.Parallel()

	attrs := cloudInventoryAttributes(map[string]any{
		"attributes": map[string]any{"replicas": int(3)},
	})
	if got, ok := attrs["replicas"].(int); !ok || got != 3 {
		t.Fatalf("attributes[replicas] = %T(%v), want int(3)", attrs["replicas"], attrs["replicas"])
	}
}

// TestResolveEnrichmentRowsDecodesAttrsWithExactInt64Ballast proves the
// enrichment attributes sub-object decode tolerates a >2^53 integer next
// to an allowlisted string attribute and still projects the string. The
// downstream allowlist copies only string/bool attributes, so no numeric
// value is observable past this decode; the pin is that the persisted-fact
// sub-object now goes through the exact decoder without failing the row.
func TestResolveEnrichmentRowsDecodesAttrsWithExactInt64Ballast(t *testing.T) {
	t.Parallel()

	rows := &fake.Rows{Data: [][]any{{
		"source_fact", "fact-1", "", "", "", "", "", "",
		[]byte(`{"instance_type":"m7i.large","exact_count":9007199254740993}`),
	}}}
	targets := map[string]cloudResourceEnrichTarget{
		"uid-1": {UID: "uid-1", ResourceType: "aws_ec2_instance", SourceFactID: "fact-1"},
	}
	out, err := resolveEnrichmentRows(context.Background(), nil, targets, rows, true, nil)
	if err != nil {
		t.Fatalf("resolveEnrichmentRows() error = %v", err)
	}
	enrichment, ok := out["uid-1"]
	if !ok {
		t.Fatalf("out = %v, want uid-1 enrichment", out)
	}
	if got := enrichment.Attributes["instance_type"]; got != "m7i.large" {
		t.Fatalf("Attributes[instance_type] = %v, want m7i.large", got)
	}
}

// TestParseFrameworkSemanticsWithExactInt64Ballast proves the
// framework_semantics sub-object decode still extracts string routes when
// the blob carries a >2^53 integer. Route reads are string-only, so the
// pin is that the persisted-fact sub-object goes through the exact
// decoder without dropping the framework evidence.
func TestParseFrameworkSemanticsWithExactInt64Ballast(t *testing.T) {
	t.Parallel()

	raw := []byte(`{
		"exact_metric":9007199254740993,
		"frameworks":["rails"],
		"rails":{"route_paths":["/reports/:id"],"exact_metric":9007199254740993}
	}`)
	results := parseFrameworkSemantics("app/routes.rb", raw)
	if len(results) != 1 || results[0].Framework != "rails" {
		t.Fatalf("results = %+v, want one rails result", results)
	}
	if len(results[0].RoutePaths) != 1 || results[0].RoutePaths[0] != "/reports/:id" {
		t.Fatalf("RoutePaths = %v, want [/reports/:id]", results[0].RoutePaths)
	}
}
