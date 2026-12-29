// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// TestAWSTimingsHostVerdictAndPagination proves post-relay host-verdict
// suppression, v1alpha3 multi-page merge with saturation, and continuation
// verdict replacement.
func TestAWSTimingsHostVerdictAndPagination(t *testing.T) {
	t.Parallel()

	t.Run("host verdict triggered after relay population never relays AWS timings", func(t *testing.T) {
		t.Parallel()
		// Page 0 is a valid v1alpha3 single-page result whose declared
		// TotalFacts=1 mismatches the 0 assembled facts AFTER collectPages
		// merges call.AWSReadTimings into relay.awsReadTimings.
		item := awsCarryItem()
		page0 := pagedCall(item, nil, &ResultPage{TotalFacts: 1})
		page0.Result.Claim.CollectorKind = string(scope.CollectorAWS)
		page0.Result.Claim.Scope.Kind = string(scope.KindAccount)
		page0.Result.State = sdkcollector.ResultPartial
		page0.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}

		recorder := &recordingResultRecorder{}
		manifest, grants := awsCarryManifest(awsCarryKinds...)
		manifest.Spec.Runtime.SDKProtocol = component.CollectorSDKProtocolV1Alpha3
		source, err := NewSource(Config{
			Manifest:            manifest,
			CollectorInstanceID: item.CollectorInstanceID,
			ScopeKind:           scope.KindAccount,
			ConfigHandle:        "cfg-scorecard",
			Runner: &decodingRunner{pages: []wirePage{
				{call: page0, stderr: `{"msg":"service read","service":"ec2","duration_ms":42}` + "\n"},
			}},
			StatusRecorder: recorder,
			Clock:          testObservedAt,
			Grants:         grants,
		})
		if err != nil {
			t.Fatalf("NewSource() error = %v", err)
		}
		_, _, _ = source.NextClaimed(context.Background(), item)
		if len(recorder.results) != 1 {
			t.Fatalf("results = %d, want 1", len(recorder.results))
		}
		record := recorder.results[0]
		if record.Origin != ResultOriginHost || record.FailureClass != FailureClassInvalidResult || record.AWSReadTimings != nil {
			t.Fatalf("host verdict = %+v, want ResultOriginHost/invalid_result with nil AWSReadTimings", record)
		}
	})

	t.Run("page 0 timings survive snapshot continuation page", func(t *testing.T) {
		t.Parallel()
		item := awsCarryItem()
		page0 := pagedCall(item, nil, &ResultPage{Cursor: "cursor-1", More: true, TotalFacts: 0})
		page0.Result.Claim.CollectorKind = string(scope.CollectorAWS)
		page0.Result.Claim.Scope.Kind = string(scope.KindAccount)
		page0.Result.State = sdkcollector.ResultPartial
		page0.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}
		page1 := pagedCall(item, nil, &ResultPage{PageIndex: 1, TotalFacts: 0})
		page1.Result.Claim.CollectorKind = string(scope.CollectorAWS)
		page1.Result.Claim.Scope.Kind = string(scope.KindAccount)
		page1.Result.State = sdkcollector.ResultPartial
		page1.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}

		recorder := &recordingResultRecorder{}
		manifest, grants := awsCarryManifest(awsCarryKinds...)
		manifest.Spec.Runtime.SDKProtocol = component.CollectorSDKProtocolV1Alpha3
		source, err := NewSource(Config{
			Manifest:            manifest,
			CollectorInstanceID: item.CollectorInstanceID,
			ScopeKind:           scope.KindAccount,
			ConfigHandle:        "cfg-scorecard",
			Runner: &decodingRunner{pages: []wirePage{
				{call: page0, stderr: `{"msg":"service read","service":"ec2","duration_ms":500}` + "\n"},
				{call: page1, stderr: ""},
			}},
			StatusRecorder: recorder,
			Clock:          testObservedAt,
			Grants:         grants,
		})
		if err != nil {
			t.Fatalf("NewSource() error = %v", err)
		}
		if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v, want true nil", ok, err)
		}
		if len(recorder.results) != 1 {
			t.Fatalf("results = %d, want 1", len(recorder.results))
		}
		want := &AWSReadTimings{Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 500}}}
		if !reflect.DeepEqual(recorder.results[0].AWSReadTimings, want) {
			t.Fatalf("AWSReadTimings = %#v, want %#v", recorder.results[0].AWSReadTimings, want)
		}
	})

	t.Run("two-page NextClaimed merges timings and dropped records across both pages", func(t *testing.T) {
		t.Parallel()
		item := awsCarryItem()
		page0 := pagedCall(item, nil, &ResultPage{Cursor: "cursor-1", More: true, TotalFacts: 0})
		page0.Result.Claim.CollectorKind = string(scope.CollectorAWS)
		page0.Result.Claim.Scope.Kind = string(scope.KindAccount)
		page0.Result.State = sdkcollector.ResultPartial
		page0.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}
		page1 := pagedCall(item, nil, &ResultPage{PageIndex: 1, TotalFacts: 0})
		page1.Result.Claim.CollectorKind = string(scope.CollectorAWS)
		page1.Result.Claim.Scope.Kind = string(scope.KindAccount)
		page1.Result.State = sdkcollector.ResultPartial
		page1.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}

		recorder := &recordingResultRecorder{}
		manifest, grants := awsCarryManifest(awsCarryKinds...)
		manifest.Spec.Runtime.SDKProtocol = component.CollectorSDKProtocolV1Alpha3
		source, err := NewSource(Config{
			Manifest:            manifest,
			CollectorInstanceID: item.CollectorInstanceID,
			ScopeKind:           scope.KindAccount,
			ConfigHandle:        "cfg-scorecard",
			Runner: &decodingRunner{pages: []wirePage{
				{
					call: page0,
					stderr: strings.Join([]string{
						`{"msg":"service read","service":"ec2","duration_ms":500}`,
						`{"msg":"posture read","service":"inspector2","duration_ms":100,"coverage_pages":1,"finding_pages":2,"rows":10}`,
						`{"msg":"service read","service":"ec2","duration_ms":5,"bogus":1}`,
					}, "\n") + "\n",
				},
				{
					call: page1,
					stderr: strings.Join([]string{
						`{"msg":"service read","service":"ec2","duration_ms":300}`,
						`{"msg":"service read","service":"iam","duration_ms":150}`,
						`{"msg":"posture read","service":"inspector2","duration_ms":200,"coverage_pages":3,"finding_pages":4,"rows":20}`,
						`{"msg":"posture read","service":"ec2","duration_ms":10,"coverage_pages":1,"finding_pages":1}`,
						`{"msg":"service read","service":"unknown_svc","duration_ms":10}`,
					}, "\n") + "\n",
				},
			}},
			StatusRecorder: recorder,
			Clock:          testObservedAt,
			Grants:         grants,
		})
		if err != nil {
			t.Fatalf("NewSource() error = %v", err)
		}
		if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v, want true nil", ok, err)
		}
		if len(recorder.results) != 1 || recorder.results[0].Origin != ResultOriginSDK {
			t.Fatalf("results = %#v, want 1 SDK result", recorder.results)
		}
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{
				{Service: "ec2", DurationMS: 800},
				{Service: "iam", DurationMS: 150},
			},
			Posture: &AWSPostureReadFigures{
				DurationMS:    300,
				CoveragePages: 4,
				FindingPages:  6,
				Rows:          30,
			},
			DroppedRecords: 3,
		}
		if !reflect.DeepEqual(recorder.results[0].AWSReadTimings, want) {
			t.Fatalf("merged AWSReadTimings = %#v, want %#v", recorder.results[0].AWSReadTimings, want)
		}
	})

	t.Run("mergeAWSReadTimings saturates on MaxInt64 overflow and ORs truncation", func(t *testing.T) {
		t.Parallel()
		a := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: math.MaxInt64 - 10}},
			Posture: &AWSPostureReadFigures{
				DurationMS:    math.MaxInt64 - 10,
				CoveragePages: math.MaxInt64 - 10,
				FindingPages:  math.MaxInt64 - 10,
				Rows:          math.MaxInt64 - 10,
			},
			DroppedRecords: math.MaxInt64 - 1,
			Truncated:      false,
		}
		b := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 100}, {Service: "iam", DurationMS: 40}},
			Posture: &AWSPostureReadFigures{
				DurationMS:    100,
				CoveragePages: 100,
				FindingPages:  100,
				Rows:          100,
			},
			DroppedRecords: 10,
			Truncated:      true,
		}
		merged := mergeAWSReadTimings(mergeAWSReadTimings(nil, a), b)
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{
				{Service: "ec2", DurationMS: math.MaxInt64},
				{Service: "iam", DurationMS: 40},
			},
			Posture: &AWSPostureReadFigures{
				DurationMS:    math.MaxInt64,
				CoveragePages: math.MaxInt64,
				FindingPages:  math.MaxInt64,
				Rows:          math.MaxInt64,
			},
			DroppedRecords: math.MaxInt64,
			Truncated:      true,
		}
		if !reflect.DeepEqual(merged, want) {
			t.Fatalf("mergeAWSReadTimings() = %#v, want %#v", merged, want)
		}
		// Reverse Truncated order (true || false == true).
		rev := mergeAWSReadTimings(&AWSReadTimings{Truncated: true}, &AWSReadTimings{DroppedRecords: 1})
		if !rev.Truncated || rev.DroppedRecords != 1 {
			t.Fatalf("reverse truncated merge = %#v, want Truncated=true DroppedRecords=1", rev)
		}
	})

	t.Run("continuation verdict page replaces earlier page timings on SDK verdict", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name          string
			verdictStderr string
			want          *AWSReadTimings
		}{
			{
				name:          "verdict page with no timings clears page 0 timings",
				verdictStderr: "",
				want:          nil,
			},
			{
				name:          "verdict page with its own timings replaces page 0 timings",
				verdictStderr: `{"msg":"service read","service":"iam","duration_ms":77}` + "\n",
				want:          &AWSReadTimings{Services: []AWSServiceReadTiming{{Service: "iam", DurationMS: 77}}},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				item := awsCarryItem()
				page0 := pagedCall(item, nil, &ResultPage{Cursor: "cursor-1", More: true, TotalFacts: 0})
				page0.Result.Claim.CollectorKind = string(scope.CollectorAWS)
				page0.Result.Claim.Scope.Kind = string(scope.KindAccount)
				page0.Result.State = sdkcollector.ResultPartial
				page0.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}
				verdict := CallResult{Result: baseResult(item, sdkcollector.ResultRetryable)}
				verdict.Result.ProtocolVersion = collectorSDKProtocolV1Alpha3
				verdict.Result.Claim.CollectorKind = string(scope.CollectorAWS)
				verdict.Result.Claim.Scope.Kind = string(scope.KindAccount)
				verdict.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusFailure, FailureClass: "cursor_expired", RetryAfterSeconds: 10}}

				recorder := &recordingResultRecorder{}
				manifest, grants := awsCarryManifest(awsCarryKinds...)
				manifest.Spec.Runtime.SDKProtocol = component.CollectorSDKProtocolV1Alpha3
				source, err := NewSource(Config{
					Manifest:            manifest,
					CollectorInstanceID: item.CollectorInstanceID,
					ScopeKind:           scope.KindAccount,
					ConfigHandle:        "cfg-scorecard",
					Runner: &decodingRunner{pages: []wirePage{
						{call: page0, stderr: `{"msg":"service read","service":"ec2","duration_ms":500}` + "\n"},
						{call: verdict, stderr: tc.verdictStderr},
					}},
					StatusRecorder: recorder,
					Clock:          testObservedAt,
					Grants:         grants,
				})
				if err != nil {
					t.Fatalf("NewSource() error = %v", err)
				}
				_, _, _ = source.NextClaimed(context.Background(), item)
				if len(recorder.results) != 1 {
					t.Fatalf("results = %d, want 1", len(recorder.results))
				}
				record := recorder.results[0]
				if record.Origin != ResultOriginSDK || record.State != sdkcollector.ResultRetryable {
					t.Fatalf("verdict origin/state = %q/%q (class=%q), want sdk/retryable", record.Origin, record.State, record.FailureClass)
				}
				if !reflect.DeepEqual(record.AWSReadTimings, tc.want) {
					t.Fatalf("verdict AWSReadTimings = %#v, want %#v", record.AWSReadTimings, tc.want)
				}
			})
		}
	})
}
