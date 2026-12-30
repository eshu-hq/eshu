// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// collectorGolden is the shape of the AWS collector's warning goldens. The
// files under testdata are byte-identical copies of the collector's own
// testdata, so a change to what the collector emits must be copied here and
// re-proven against the carry predicate.
type collectorGolden struct {
	Input struct {
		ObservedAt time.Time `json:"observed_at"`
	} `json:"input"`
	Expected struct {
		Kind           string         `json:"kind"`
		Payload        map[string]any `json:"payload"`
		SchemaVersion  string         `json:"schema_version"`
		SourceRecordID string         `json:"source_record_id"`
		SourceURI      string         `json:"source_uri"`
		StableKey      string         `json:"stable_key"`
	} `json:"expected"`
}

// goldenWarning decodes one collector golden into the envelope the extension
// host would build from it.
func goldenWarning(t *testing.T, name string) facts.Envelope {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var golden collectorGolden
	if err := decoder.Decode(&golden); err != nil {
		t.Fatalf("decode golden %s: %v", name, err)
	}
	return envelopeFor(sdkcollector.Fact{
		Kind:             golden.Expected.Kind,
		SchemaVersion:    golden.Expected.SchemaVersion,
		StableKey:        golden.Expected.StableKey,
		SourceConfidence: sdkcollector.SourceConfidenceReported,
		ObservedAt:       golden.Input.ObservedAt,
		SourceRef: sdkcollector.SourceRef{
			SourceSystem: "aws", FactKey: golden.Expected.StableKey,
			URI: golden.Expected.SourceURI, RecordID: golden.Expected.SourceRecordID,
		},
		Payload: golden.Expected.Payload,
	})
}

// TestDecideSlicesCarriesCollectorLoaderFailedGoldens pins the carry predicate
// to the exact aws_warning JSON the AWS collector emits: a throttled loader
// and a claim-budget-exhausted loader (network_timeout) both stamp effect
// "loader-failed", and both must carry. Each golden runs in its own
// generation because the collector derives the warning stable key from
// operation, resource, and effect only, so one generation cannot hold both
// for the same service and region.
func TestDecideSlicesCarriesCollectorLoaderFailedGoldens(t *testing.T) {
	t.Parallel()
	cases := []struct {
		file      string
		wantClass string
		wantCode  string
	}{
		{file: "aws_warning_loader_failed_throttled.json", wantClass: awsv1.ErrorClassThrottled, wantCode: "ThrottlingException"},
		{file: "aws_warning_loader_failed_budget_exhausted.json", wantClass: awsv1.ErrorClassNetworkTimeout, wantCode: "ClaimBudgetExhausted"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			envelope := goldenWarning(t, tc.file)

			warning, err := factschema.DecodeAWSWarning(factenvelope.FactSchemaFromInternal(envelope))
			if err != nil {
				t.Fatalf("DecodeAWSWarning(%s) error = %v", tc.file, err)
			}
			if warning.ErrorClass == nil || *warning.ErrorClass != tc.wantClass {
				t.Fatalf("decoded error_class = %v, want %q", warning.ErrorClass, tc.wantClass)
			}
			if code, _ := warning.Attributes["error_code"].(string); code != tc.wantCode {
				t.Fatalf("decoded attributes.error_code = %q, want %q", code, tc.wantCode)
			}

			got, rejected := DecideSlices([]facts.Envelope{envelope})
			want := []Slice{{ServiceKind: "inspector2", Region: "us-east-1", ErrorClass: tc.wantClass, ErrorCode: tc.wantCode, SoleLoader: true}}
			if !reflect.DeepEqual(got, want) || rejected != 0 {
				t.Fatalf("DecideSlices(%s) = %+v rejected=%d, want %+v rejected=0", tc.file, got, rejected, want)
			}

			// The same warning beside an own fact for that service and region
			// is a partial load, not a whole-service failure, so it never
			// carries.
			own := findingFact("inspector2", "us-east-1", "insp-1")
			if got, _ := DecideSlices([]facts.Envelope{envelope, own}); len(got) != 0 {
				t.Fatalf("DecideSlices(%s + own finding) = %+v, want none", tc.file, got)
			}
		})
	}
}
