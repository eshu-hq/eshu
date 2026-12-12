// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/component"
	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

const (
	awsAccountSentinel   = "999888777666"
	awsRegionSentinel    = "ap-southeast-4"
	awsErrorCodeSentinel = "SecretInternalErrorCode99"
)

// awsTimingsStderr mirrors the production slog JSON lines emitted by
// eshu-collector-aws-cloud (internal/live/collect_read.go and
// internal/live/inspector2_posture_tail.go), laced with non-timing collector
// lines, hostile lines, and sentinel strings that must never reach host logs.
func awsTimingsStderr() string {
	return strings.Join([]string{
		"panic: open " + relayPathSentinel,
		`{"time":"2026-12-12T16:00:01Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ec2","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":1420,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:02Z","level":"WARN","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ec2","region":"` + awsRegionSentinel + `","pass":"end_of_pass_retry","duration_ms":730,"outcome":"throttled","error_code":"` + awsErrorCodeSentinel + `"}`,
		`{"time":"2026-12-12T16:00:03Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"iam","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":310,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:04Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":45200,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:05Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ssm_host_inventory","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":900,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:06Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"trustedadvisor","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":400,"outcome":"ok","error_code":""}`,
		// Hostile lines that must be dropped whole without poisoning valid records.
		`{"time":"2026-12-12T16:00:07Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"s3","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":55,"outcome":"ok","error_code":"","token":"` + relayTokenSentinel + `"}`,
		`{"time":"2026-12-12T16:00:08Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"totally_unknown_svc","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":999,"outcome":"ok","error_code":""}`,
		// Non-timing AWS collector diagnostic lines (ignored cleanly).
		`{"time":"2026-12-12T16:00:09Z","level":"WARN","msg":"claim budget exhausted during service read","account_id":"` + awsAccountSentinel + `","service":"rds","region":"` + awsRegionSentinel + `","pass":"initial","service_in_flight":"rds"}`,
		`{"time":"2026-12-12T16:00:10Z","level":"WARN","msg":"posture read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"` + awsRegionSentinel + `","duration_ms":8500,"coverage_pages":12,"finding_pages":45,"rows":320,"outcome":"truncated","stop_reason":"deadline","error_code":"` + awsErrorCodeSentinel + `"}`,
	}, "\n") + "\n"
}

func awsTimingsHelper(t *testing.T, collectorKind scope.CollectorKind, state sdkcollector.ResultState) {
	t.Helper()
	var request Request
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	item := testWorkItem()
	if collectorKind == scope.CollectorAWS {
		item = awsCarryItem()
	}
	result := baseResult(item, state)
	result.Claim = request.Claim
	switch state {
	case sdkcollector.ResultComplete, sdkcollector.ResultUnchanged:
		result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusComplete}}
	case sdkcollector.ResultPartial:
		result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}
	case sdkcollector.ResultRetryable:
		result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusFailure, FailureClass: "provider_error", RetryAfterSeconds: 30}}
	case sdkcollector.ResultTerminal:
		result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusFailure, FailureClass: "auth_failed"}}
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		t.Fatalf("encode result: %v", err)
	}
	_, _ = os.Stderr.WriteString(awsTimingsStderr())
	os.Exit(0)
}

func awsRelayLog(t *testing.T, helper string, isAWS bool) (map[string]any, string) {
	t.Helper()
	runner := ProcessRunner{
		Command: os.Args[0],
		Args:    []string{"-test.run=^" + t.Name() + "$"},
		Env:     []string{"ESHU_EXTENSIONHOST_PROCESS_HELPER=" + helper},
	}
	var logs bytes.Buffer
	telemetry := NewStatusTelemetry(nil, slog.New(slog.NewJSONHandler(&logs, nil)))
	var source *Source
	item := testWorkItem()
	if isAWS {
		item = awsCarryItem()
		manifest, grants := awsCarryManifest(awsCarryKinds...)
		var err error
		source, err = NewSource(Config{
			Manifest:            manifest,
			CollectorInstanceID: item.CollectorInstanceID,
			ScopeKind:           scope.KindAccount,
			ConfigHandle:        "cfg-scorecard",
			Runner:              runner,
			StatusRecorder:      telemetry,
			Grants:              grants,
		})
		if err != nil {
			t.Fatalf("NewSource() error = %v", err)
		}
	} else {
		source = mustNewSource(t, runner, telemetry)
	}
	item.LeaseExpiresAt = time.Now().Add(time.Minute)
	_, _, _ = source.NextClaimed(context.Background(), item)

	raw := strings.TrimSpace(logs.String())
	if raw == "" {
		t.Fatal("no log line written")
	}
	lines := strings.Split(raw, "\n")
	if len(lines) != 1 {
		t.Fatalf("log lines = %d, want exactly 1: %s", len(lines), raw)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatalf("log line is not JSON: %v", err)
	}
	return line, raw
}

func assertNoAWSSentinels(t *testing.T, raw string) {
	t.Helper()
	assertNoRelaySentinels(t, raw)
	for _, sentinel := range []string{awsAccountSentinel, awsRegionSentinel, awsErrorCodeSentinel, "totally_unknown_svc"} {
		if strings.Contains(raw, sentinel) {
			t.Fatalf("host log leaked AWS satellite content %q: %s", sentinel, raw)
		}
	}
}

// TestParseAWSReadTimingsProductionRecords proves production service read and
// posture read lines parse, aggregate across regions/retries, sort
// deterministically, saturate on overflow, and cover the full static AWS
// vocabulary (eshu-hq/eshu#12630).
func TestParseAWSReadTimingsProductionRecords(t *testing.T) {
	t.Parallel()

	got := parseAWSReadTimings([]byte(awsTimingsStderr()))
	want := &AWSReadTimings{
		Services: []AWSServiceReadTiming{
			{Service: "ec2", DurationMS: 2150},
			{Service: "iam", DurationMS: 310},
			{Service: "inspector2", DurationMS: 45200},
			{Service: "ssm_host_inventory", DurationMS: 900},
			{Service: "trustedadvisor", DurationMS: 400},
		},
		Posture: &AWSPostureReadFigures{
			DurationMS:    8500,
			CoveragePages: 12,
			FindingPages:  45,
			Rows:          320,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseAWSReadTimings() = %#v, want %#v", got, want)
	}

	// Multiple posture read regions sum cleanly and saturate on MaxInt64 overflow.
	multiPosture := strings.Join([]string{
		`{"msg":"posture read","service":"inspector2","duration_ms":9223372036854775800,"coverage_pages":10,"finding_pages":20,"rows":30}`,
		`{"msg":"posture read","service":"inspector2","duration_ms":100,"coverage_pages":5,"finding_pages":7,"rows":11}`,
		`{"msg":"service read","service":"ec2","duration_ms":9223372036854775800}`,
		`{"msg":"service read","service":"ec2","duration_ms":100}`,
	}, "\n") + "\n"
	gotMulti := parseAWSReadTimings([]byte(multiPosture))
	wantMulti := &AWSReadTimings{
		Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: math.MaxInt64}},
		Posture: &AWSPostureReadFigures{
			DurationMS:    math.MaxInt64,
			CoveragePages: 15,
			FindingPages:  27,
			Rows:          41,
		},
	}
	if !reflect.DeepEqual(gotMulti, wantMulti) {
		t.Fatalf("multi-region saturation = %#v, want %#v", gotMulti, wantMulti)
	}

	// Host-owned AWS service vocabulary covers all freshness service kinds plus
	// collector-only ssm_host_inventory and trustedadvisor.
	for _, svc := range append(awsfreshness.SupportedServiceKinds(), "ssm_host_inventory", "trustedadvisor") {
		canon, ok := canonicalAWSService(svc)
		if !ok || canon != svc {
			t.Fatalf("canonicalAWSService(%q) = (%q, %t), want (%q, true)", svc, canon, ok, svc)
		}
	}
}

// TestParseAWSReadTimingsDropsHostileLines proves AC2: any record with an
// unknown key, duplicate or case-variant key, non-integer value (negative,
// float, string, bool, null, overflow, object/array), missing required key,
// unknown service name, malformed JSON, trailing junk, or size-bound overflow
// is dropped whole.
func TestParseAWSReadTimingsDropsHostileLines(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"empty":                                  "",
		"plain non-json line":                    "panic: something\n",
		"unrelated json line":                    `{"msg":"other","service":"ec2","duration_ms":10}` + "\n",
		"service read unknown key":               `{"msg":"service read","service":"ec2","duration_ms":10,"secret":"nope"}` + "\n",
		"service read posture-only key":          `{"msg":"service read","service":"ec2","duration_ms":10,"coverage_pages":1}` + "\n",
		"service read stop_reason key":           `{"msg":"service read","service":"ec2","duration_ms":10,"stop_reason":""}` + "\n",
		"service read case-variant key":          `{"msg":"service read","service":"ec2","Duration_MS":10}` + "\n",
		"service read duplicate key":             `{"msg":"service read","service":"ec2","duration_ms":10,"duration_ms":20}` + "\n",
		"service read unknown service":           `{"msg":"service read","service":"not_a_real_aws_service","duration_ms":10}` + "\n",
		"service read uppercase service":         `{"msg":"service read","service":"EC2","duration_ms":10}` + "\n",
		"service read empty service":             `{"msg":"service read","service":"","duration_ms":10}` + "\n",
		"service read null service":              `{"msg":"service read","service":null,"duration_ms":10}` + "\n",
		"service read int service":               `{"msg":"service read","service":42,"duration_ms":10}` + "\n",
		"service read missing service":           `{"msg":"service read","duration_ms":10}` + "\n",
		"service read missing duration_ms":       `{"msg":"service read","service":"ec2"}` + "\n",
		"service read negative duration_ms":      `{"msg":"service read","service":"ec2","duration_ms":-1}` + "\n",
		"service read float duration_ms":         `{"msg":"service read","service":"ec2","duration_ms":1.5}` + "\n",
		"service read dot-zero float":            `{"msg":"service read","service":"ec2","duration_ms":1.0}` + "\n",
		"service read exponent float":            `{"msg":"service read","service":"ec2","duration_ms":1e3}` + "\n",
		"service read string duration_ms":        `{"msg":"service read","service":"ec2","duration_ms":"10"}` + "\n",
		"service read bool duration_ms":          `{"msg":"service read","service":"ec2","duration_ms":true}` + "\n",
		"service read null duration_ms":          `{"msg":"service read","service":"ec2","duration_ms":null}` + "\n",
		"service read overflow duration_ms":      `{"msg":"service read","service":"ec2","duration_ms":9223372036854775808}` + "\n",
		"service read huge overflow":             `{"msg":"service read","service":"ec2","duration_ms":99999999999999999999999}` + "\n",
		"service read object duration_ms":        `{"msg":"service read","service":"ec2","duration_ms":{}}` + "\n",
		"service read array duration_ms":         `{"msg":"service read","service":"ec2","duration_ms":[]}` + "\n",
		"service read trailing garbage":          `{"msg":"service read","service":"ec2","duration_ms":10} trailing` + "\n",
		"service read truncated json":            `{"msg":"service read","service":"ec2","duration_ms":10` + "\n",
		"posture read unknown key":               `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"extra":1}` + "\n",
		"posture read pass key":                  `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"pass":"initial"}` + "\n",
		"posture read unknown service":           `{"msg":"posture read","service":"bogus","duration_ms":10,"coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read null service":              `{"msg":"posture read","service":null,"duration_ms":10,"coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read missing coverage_pages":    `{"msg":"posture read","duration_ms":10,"finding_pages":2}` + "\n",
		"posture read missing finding_pages":     `{"msg":"posture read","duration_ms":10,"coverage_pages":1}` + "\n",
		"posture read missing duration_ms":       `{"msg":"posture read","coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read negative coverage_pages":   `{"msg":"posture read","duration_ms":10,"coverage_pages":-1,"finding_pages":2}` + "\n",
		"posture read float finding_pages":       `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2.5}` + "\n",
		"posture read string rows":               `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"rows":"5"}` + "\n",
		"posture read null rows":                 `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"rows":null}` + "\n",
		"posture read bool coverage_pages":       `{"msg":"posture read","duration_ms":10,"coverage_pages":false,"finding_pages":2}` + "\n",
		"posture read overflow finding_pages":    `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":9223372036854775808}` + "\n",
		"oversize line skipped":                  `{"msg":"service read","service":"ec2","duration_ms":10,"account_id":"` + strings.Repeat("a", maxStderrRecordBytes) + `"}` + "\n",
		"past scan window skipped":               strings.Repeat("x\n", maxScannedStderrBytes/2) + `{"msg":"service read","service":"ec2","duration_ms":10}` + "\n",
		"claim budget exhausted line not timing": `{"msg":"claim budget exhausted during service read","service":"ec2","service_in_flight":"ec2"}` + "\n",
	}
	for name, stderr := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := parseAWSReadTimings([]byte(stderr)); got != nil {
				t.Fatalf("parseAWSReadTimings() = %#v, want nil", got)
			}
		})
	}
}

// TestAWSClaimRelaysReadTimingsEndToEnd proves AC1 end-to-end through a real
// ProcessRunner child and StatusTelemetry JSON log across complete, partial
// (the ClaimBudgetExhausted state), and unchanged AWS claims.
func TestAWSClaimRelaysReadTimingsEndToEnd(t *testing.T) {
	switch os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") {
	case "aws-complete":
		awsTimingsHelper(t, scope.CollectorAWS, sdkcollector.ResultComplete)
	case "aws-partial":
		awsTimingsHelper(t, scope.CollectorAWS, sdkcollector.ResultPartial)
	case "aws-unchanged":
		awsTimingsHelper(t, scope.CollectorAWS, sdkcollector.ResultUnchanged)
	}

	for _, helper := range []string{"aws-complete", "aws-partial", "aws-unchanged"} {
		t.Run(helper, func(t *testing.T) {
			line, raw := awsRelayLog(t, helper, true)
			services, ok := line[contract.LogKeyExtensionStatusAWSServiceReadMS].(map[string]any)
			if !ok {
				t.Fatalf("%s missing %s object: %s", helper, contract.LogKeyExtensionStatusAWSServiceReadMS, raw)
			}
			wantServices := map[string]any{
				"ec2":                float64(2150),
				"iam":                float64(310),
				"inspector2":         float64(45200),
				"ssm_host_inventory": float64(900),
				"trustedadvisor":     float64(400),
			}
			if !reflect.DeepEqual(services, wantServices) {
				t.Fatalf("%s services = %#v, want %#v", helper, services, wantServices)
			}
			for key, want := range map[string]float64{
				contract.LogKeyExtensionStatusAWSPostureDurationMS:    8500,
				contract.LogKeyExtensionStatusAWSPostureCoveragePages: 12,
				contract.LogKeyExtensionStatusAWSPostureFindingPages:  45,
				contract.LogKeyExtensionStatusAWSPostureRows:          320,
			} {
				if got, ok := line[key].(float64); !ok || got != want {
					t.Fatalf("%s log %s = %v, want %v (line: %s)", helper, key, line[key], want, raw)
				}
			}
			assertNoAWSSentinels(t, raw)
		})
	}
}

// TestNonAWSClaimDoesNotRelayAWSReadTimings proves non-AWS collectors are
// unaffected even when their stderr carries valid AWS service/posture read lines.
func TestNonAWSClaimDoesNotRelayAWSReadTimings(t *testing.T) {
	if os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") == "non-aws-complete" {
		awsTimingsHelper(t, scope.CollectorKind("repo"), sdkcollector.ResultComplete)
	}

	line, raw := awsRelayLog(t, "non-aws-complete", false)
	for _, key := range []string{
		contract.LogKeyExtensionStatusAWSServiceReadMS,
		contract.LogKeyExtensionStatusAWSPostureDurationMS,
		contract.LogKeyExtensionStatusAWSPostureCoveragePages,
		contract.LogKeyExtensionStatusAWSPostureFindingPages,
		contract.LogKeyExtensionStatusAWSPostureRows,
	} {
		if _, present := line[key]; present {
			t.Fatalf("non-aws claim logged %s, want none: %s", key, raw)
		}
	}
	assertNoAWSSentinels(t, raw)
}

// TestAWSTimingsOCIRunnerHostVerdictAndPagination proves OCI runner parity,
// non-AWS gating, host-verdict suppression, and v1alpha3 page survival.
func TestAWSTimingsOCIRunnerHostVerdictAndPagination(t *testing.T) {
	t.Parallel()

	t.Run("OCI runner gates on aws collector kind", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			kind string
			want bool
		}{
			{kind: string(scope.CollectorAWS), want: true},
			{kind: "repo", want: false},
		} {
			req := ociTestRequest()
			req.Claim.CollectorKind = tc.kind
			runner := OCIRunner{
				ImageRef: ociTestDigest,
				exec: func(_ context.Context, _ string, _ []string, _ []byte, stdout, stderr io.Writer) error {
					_, _ = stdout.Write([]byte(`{"protocol_version":"` + sdkcollector.ProtocolVersionV1Alpha1 + `","state":"partial"}`))
					_, _ = stderr.Write([]byte(awsTimingsStderr()))
					return nil
				},
			}
			call, err := runner.RunPagedCollector(context.Background(), req)
			if err != nil {
				t.Fatalf("kind %s: RunPagedCollector() error = %v", tc.kind, err)
			}
			if got := call.AWSReadTimings != nil; got != tc.want {
				t.Fatalf("kind %s: AWSReadTimings present = %t, want %t", tc.kind, got, tc.want)
			}
		}
	})

	t.Run("host verdict never relays AWS timings", func(t *testing.T) {
		t.Parallel()
		item := awsCarryItem()
		result := baseResult(item, sdkcollector.ResultPartial)
		result.Claim.CollectorKind = string(scope.CollectorAWS)
		result.Claim.WorkItemID = "work-mismatch"
		result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}
		recorder := &recordingResultRecorder{}
		manifest, grants := awsCarryManifest(awsCarryKinds...)
		source, err := NewSource(Config{
			Manifest:            manifest,
			CollectorInstanceID: item.CollectorInstanceID,
			ScopeKind:           scope.KindAccount,
			ConfigHandle:        "cfg-scorecard",
			Runner: figuresPagedRunner{call: CallResult{
				Result:         result,
				AWSReadTimings: &AWSReadTimings{Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 42}}},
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
		if recorder.results[0].Origin != ResultOriginHost || recorder.results[0].AWSReadTimings != nil {
			t.Fatalf("host verdict = %+v, want ResultOriginHost with nil AWSReadTimings", recorder.results[0])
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

	t.Run("multi-page merge and verdict page replacement", func(t *testing.T) {
		t.Parallel()
		a := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 100}},
			Posture:  &AWSPostureReadFigures{DurationMS: 50, CoveragePages: 1, FindingPages: 2, Rows: 10},
		}
		b := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 200}, {Service: "iam", DurationMS: 40}},
			Posture:  &AWSPostureReadFigures{DurationMS: 75, CoveragePages: 3, FindingPages: 4, Rows: 20},
		}
		merged := mergeAWSReadTimings(mergeAWSReadTimings(nil, a), b)
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 300}, {Service: "iam", DurationMS: 40}},
			Posture:  &AWSPostureReadFigures{DurationMS: 125, CoveragePages: 4, FindingPages: 6, Rows: 30},
		}
		if !reflect.DeepEqual(merged, want) {
			t.Fatalf("mergeAWSReadTimings() = %#v, want %#v", merged, want)
		}

		// Continuation verdict page replaces earlier page's timings with its own (nil here).
		item := awsCarryItem()
		page0 := pagedCall(item, nil, &ResultPage{Cursor: "cursor-1", More: true, TotalFacts: 0})
		page0.Result.Claim.CollectorKind = string(scope.CollectorAWS)
		page0.Result.Claim.Scope.Kind = string(scope.KindAccount)
		page0.Result.State = sdkcollector.ResultPartial
		page0.Result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true, WarningCount: 1}}
		verdict := CallResult{Result: baseResult(item, sdkcollector.ResultRetryable)}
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
				{call: verdict, stderr: ""},
			}},
			StatusRecorder: recorder,
			Clock:          testObservedAt,
			Grants:         grants,
		})
		if err != nil {
			t.Fatalf("NewSource() error = %v", err)
		}
		_, _, _ = source.NextClaimed(context.Background(), item)
		if len(recorder.results) != 1 || recorder.results[0].AWSReadTimings != nil {
			t.Fatalf("verdict results = %#v, want 1 result with nil AWSReadTimings", recorder.results)
		}
	})
}
