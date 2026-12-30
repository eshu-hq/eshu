// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// relationshipGoldens are byte-identical copies of the aws_relationship
// payloads the AWS collector's parity tests freeze (see README.md, "Golden
// origins"). One is regional, one is aws-global.
var relationshipGoldens = []struct {
	file    string
	service string
	region  string
}{
	{file: "aws_relationship_s3_bucket_logs_to_bucket.json", service: "s3", region: "us-east-1"},
	{file: "aws_relationship_iam_role_trusts_principal.json", service: "iam", region: GlobalRegion},
}

// readRelationshipGolden decodes one golden payload with json.Number, the
// way the carry reader decodes stored payloads.
func readRelationshipGolden(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		t.Fatalf("decode golden %s: %v", name, err)
	}
	return payload
}

func relationshipEnvelope(payload map[string]any) facts.Envelope {
	return envelopeFor(sdkcollector.Fact{
		Kind: "aws_relationship", SchemaVersion: "1.0.0", StableKey: "rel-golden",
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "rel-golden", URI: "aws://rel", RecordID: "rel-golden"},
		Payload:   payload,
	})
}

// TestCollectorRelationshipGoldensKeepServiceKindTopLevel pins the
// aws_relationship service-key exception to what the collector emits: the
// schema does not declare service_kind, but the payload carries it at the
// top level, the typed decode surfaces it in Attributes, and the typed encode
// writes it back at the top level. The carry reader filters on
// payload ->> 'service_kind', so the key must stay there.
func TestCollectorRelationshipGoldensKeepServiceKindTopLevel(t *testing.T) {
	t.Parallel()
	if key, ok := serviceKeyFor("aws_relationship"); !ok || key != ServiceKeyServiceKind {
		t.Fatalf("serviceKeyFor(aws_relationship) = %q, %v, want service_kind", key, ok)
	}
	for _, golden := range relationshipGoldens {
		t.Run(golden.file, func(t *testing.T) {
			t.Parallel()
			payload := readRelationshipGolden(t, golden.file)
			if payload["service_kind"] != golden.service || payload[regionField] != golden.region {
				t.Fatalf("golden service_kind/region = %v/%v, want %s/%s",
					payload["service_kind"], payload[regionField], golden.service, golden.region)
			}
			decoded, err := factschema.DecodeAWSRelationship(factenvelope.FactSchemaFromInternal(relationshipEnvelope(payload)))
			if err != nil {
				t.Fatalf("DecodeAWSRelationship(%s) error = %v", golden.file, err)
			}
			if decoded.ServiceKind == nil || *decoded.ServiceKind != golden.service {
				t.Fatalf("decoded ServiceKind = %v, want %q", decoded.ServiceKind, golden.service)
			}
			if decoded.Region != golden.region {
				t.Fatalf("decoded Region = %q, want %q", decoded.Region, golden.region)
			}
			encoded, err := factschema.EncodeAWSRelationship(decoded)
			if err != nil {
				t.Fatalf("EncodeAWSRelationship(%s) error = %v", golden.file, err)
			}
			if got := encoded["service_kind"]; got != golden.service {
				t.Fatalf("encoded top-level service_kind = %v, want %q (round trip moved it)", got, golden.service)
			}
			if _, nested := encoded["attributes"].(map[string]any)["service_kind"]; nested {
				t.Fatal("encoded payload nests service_kind under attributes")
			}
		})
	}
}

// TestRelationshipSchemaRequiresNonNullRegion pins the region half of the
// aws_relationship exception: the reader matches region against the failed
// region and aws-global, so the schema must require a non-null region.
func TestRelationshipSchemaRequiresNonNullRegion(t *testing.T) {
	t.Parallel()
	fields, ok := schemaFields(t, "aws_relationship")
	if !ok {
		t.Fatal("aws_relationship has no pinned schema")
	}
	if region, declared := fields[regionField]; !declared || !region.required || region.nullable {
		t.Fatalf("aws_relationship region declared=%v required=%v nullable=%v, want required non-null",
			declared, region.required, region.nullable)
	}
}

// TestDecideSlicesCountsOwnRelationshipRows proves an own aws_relationship
// row for the failed service and region means the service answered, so the
// slice does not carry; and that a relationship in another region does not
// block it.
func TestDecideSlicesCountsOwnRelationshipRows(t *testing.T) {
	t.Parallel()
	for _, golden := range relationshipGoldens {
		t.Run(golden.file, func(t *testing.T) {
			t.Parallel()
			warning := warningFact(t, golden.service, golden.region, awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed")
			own := relationshipEnvelope(readRelationshipGolden(t, golden.file))
			if got, _ := DecideSlices([]facts.Envelope{warning, own}); len(got) != 0 {
				t.Fatalf("DecideSlices(warning + own relationship) = %+v, want none", got)
			}
			if got, _ := DecideSlices([]facts.Envelope{warning}); len(got) != 1 {
				t.Fatalf("DecideSlices(warning alone) = %+v, want one slice", got)
			}
		})
	}
	other := readRelationshipGolden(t, relationshipGoldens[0].file)
	other[regionField] = "us-west-2"
	warning := warningFact(t, "s3", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed")
	if got, _ := DecideSlices([]facts.Envelope{warning, relationshipEnvelope(other)}); len(got) != 1 {
		t.Fatalf("DecideSlices(warning + us-west-2 relationship) = %+v, want the us-east-1 slice", got)
	}
}
