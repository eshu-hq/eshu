// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

func awsTimingsHelperWithStderr(t *testing.T, collectorKind scope.CollectorKind, state sdkcollector.ResultState, stderr string) {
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
	_, _ = os.Stderr.WriteString(stderr)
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

// TestAWSClaimRelaysReadTimingsEndToEnd proves AC1 end-to-end through a real
// ProcessRunner child and StatusTelemetry JSON log across complete, partial
// (the ClaimBudgetExhausted state), unchanged, dropped-only, and truncated
// (>64 KiB and >512 KiB) AWS claims.
func TestAWSClaimRelaysReadTimingsEndToEnd(t *testing.T) {
	switch os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") {
	case "aws-complete":
		awsTimingsHelperWithStderr(t, scope.CollectorAWS, sdkcollector.ResultComplete, awsTimingsStderr())
	case "aws-partial":
		awsTimingsHelperWithStderr(t, scope.CollectorAWS, sdkcollector.ResultPartial, awsTimingsStderr())
	case "aws-unchanged":
		awsTimingsHelperWithStderr(t, scope.CollectorAWS, sdkcollector.ResultUnchanged, awsTimingsStderr())
	case "aws-clean-no-drops":
		awsTimingsHelperWithStderr(t, scope.CollectorAWS, sdkcollector.ResultComplete,
			`{"msg":"service read","service":"ec2","duration_ms":10,"sdk_retries":0}`+"\n")
	case "aws-dropped-only":
		awsTimingsHelperWithStderr(t, scope.CollectorAWS, sdkcollector.ResultComplete,
			`{"msg":"service read","service":"ec2","duration_ms":10,"new_unknown_key":1}`+"\n")
	case "aws-over-64k-under-512k":
		svcLine := `{"time":"2026-12-12T16:00:01Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ec2","region":"us-east-1","pass":"initial","duration_ms":10,"sdk_retries":0,"outcome":"ok","error_code":""}` + "\n"
		repeatCount := int(defaultStderrLimitBytes)/len(svcLine) + 50
		var b strings.Builder
		for range repeatCount {
			b.WriteString(svcLine)
		}
		b.WriteString(`{"time":"2026-12-12T16:00:02Z","level":"INFO","msg":"posture read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"us-east-1","duration_ms":777,"coverage_pages":4,"finding_pages":9,"rows":55,"sdk_retries":1,"outcome":"ok","stop_reason":"","error_code":""}` + "\n")
		awsTimingsHelperWithStderr(t, scope.CollectorAWS, sdkcollector.ResultComplete, b.String())
	case "aws-truncated":
		pad := strings.Repeat("p", 1020) + "\n"
		payload := `{"msg":"service read","service":"ec2","duration_ms":25}` + "\n" +
			strings.Repeat(pad, maxAWSTimingScanBytes/len(pad)+2)
		awsTimingsHelperWithStderr(t, scope.CollectorAWS, sdkcollector.ResultComplete, payload)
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
				contract.LogKeyExtensionStatusAWSTimingRecordsDropped: 2,
			} {
				if got, ok := line[key].(float64); !ok || got != want {
					t.Fatalf("%s log %s = %v, want %v (line: %s)", helper, key, line[key], want, raw)
				}
			}
			if _, present := line[contract.LogKeyExtensionStatusAWSTimingsTruncated]; present {
				t.Fatalf("%s logged %s unexpectedly: %s", helper, contract.LogKeyExtensionStatusAWSTimingsTruncated, raw)
			}
			assertNoAWSSentinels(t, raw)
		})
	}

	t.Run("omits dropped and truncated keys when clean", func(t *testing.T) {
		line, raw := awsRelayLog(t, "aws-clean-no-drops", true)
		if _, present := line[contract.LogKeyExtensionStatusAWSTimingRecordsDropped]; present {
			t.Fatalf("clean claim logged %s unexpectedly: %s", contract.LogKeyExtensionStatusAWSTimingRecordsDropped, raw)
		}
		if _, present := line[contract.LogKeyExtensionStatusAWSTimingsTruncated]; present {
			t.Fatalf("clean claim logged %s unexpectedly: %s", contract.LogKeyExtensionStatusAWSTimingsTruncated, raw)
		}
	})

	t.Run("relays dropped count even when zero valid records survive", func(t *testing.T) {
		line, raw := awsRelayLog(t, "aws-dropped-only", true)
		if _, present := line[contract.LogKeyExtensionStatusAWSServiceReadMS]; present {
			t.Fatalf("dropped-only claim logged services unexpectedly: %s", raw)
		}
		if got, ok := line[contract.LogKeyExtensionStatusAWSTimingRecordsDropped].(float64); !ok || got != 1 {
			t.Fatalf("dropped-only %s = %v, want 1 (line: %s)", contract.LogKeyExtensionStatusAWSTimingRecordsDropped, line[contract.LogKeyExtensionStatusAWSTimingRecordsDropped], raw)
		}
	})

	t.Run("ProcessRunner captures trailing posture past 64 KiB raw stderr cap", func(t *testing.T) {
		line, raw := awsRelayLog(t, "aws-over-64k-under-512k", true)
		if got, ok := line[contract.LogKeyExtensionStatusAWSPostureDurationMS].(float64); !ok || got != 777 {
			t.Fatalf("posture duration_ms = %v, want 777 (line: %s)", line[contract.LogKeyExtensionStatusAWSPostureDurationMS], raw)
		}
		if _, present := line[contract.LogKeyExtensionStatusAWSTimingsTruncated]; present {
			t.Fatalf("under-512KiB claim logged %s unexpectedly: %s", contract.LogKeyExtensionStatusAWSTimingsTruncated, raw)
		}
		assertNoAWSSentinels(t, raw)
	})

	t.Run("ProcessRunner relays aws_timings_truncated when scan cap exceeded", func(t *testing.T) {
		line, raw := awsRelayLog(t, "aws-truncated", true)
		if got, ok := line[contract.LogKeyExtensionStatusAWSTimingsTruncated].(bool); !ok || !got {
			t.Fatalf("log %s = %v, want true (line: %s)", contract.LogKeyExtensionStatusAWSTimingsTruncated, line[contract.LogKeyExtensionStatusAWSTimingsTruncated], raw)
		}
		services, ok := line[contract.LogKeyExtensionStatusAWSServiceReadMS].(map[string]any)
		if !ok || services["ec2"] != float64(25) {
			t.Fatalf("pre-truncation ec2 timing missing: %s", raw)
		}
	})
}

// TestNonAWSClaimDoesNotRelayAWSReadTimings proves non-AWS collectors are
// unaffected even when their stderr carries valid AWS service/posture read lines.
func TestNonAWSClaimDoesNotRelayAWSReadTimings(t *testing.T) {
	if os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") == "non-aws-complete" {
		awsTimingsHelperWithStderr(t, scope.CollectorKind("repo"), sdkcollector.ResultComplete, awsTimingsStderr())
	}

	line, raw := awsRelayLog(t, "non-aws-complete", false)
	for _, key := range []string{
		contract.LogKeyExtensionStatusAWSServiceReadMS,
		contract.LogKeyExtensionStatusAWSPostureDurationMS,
		contract.LogKeyExtensionStatusAWSPostureCoveragePages,
		contract.LogKeyExtensionStatusAWSPostureFindingPages,
		contract.LogKeyExtensionStatusAWSPostureRows,
		contract.LogKeyExtensionStatusAWSTimingRecordsDropped,
		contract.LogKeyExtensionStatusAWSTimingsTruncated,
	} {
		if _, present := line[key]; present {
			t.Fatalf("non-aws claim logged %s, want none: %s", key, raw)
		}
	}
	assertNoAWSSentinels(t, raw)
}

// TestAWSTimingsOCIRunnerAndStatusGate proves OCI runner parity, streaming
// >64 KiB capture, and non-AWS gating at both runner and status.go.
func TestAWSTimingsOCIRunnerAndStatusGate(t *testing.T) {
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

	t.Run("OCI runner scans past 64 KiB raw stderr cap to capture trailing posture read", func(t *testing.T) {
		t.Parallel()
		req := ociTestRequest()
		req.Claim.CollectorKind = string(scope.CollectorAWS)
		svcLine := `{"time":"2026-12-12T16:00:01Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ec2","region":"us-east-1","pass":"initial","duration_ms":10,"sdk_retries":0,"outcome":"ok","error_code":""}` + "\n"
		repeatCount := int(defaultStderrLimitBytes)/len(svcLine) + 50
		var bigStderr strings.Builder
		for range repeatCount {
			bigStderr.WriteString(svcLine)
		}
		bigStderr.WriteString(`{"time":"2026-12-12T16:00:02Z","level":"INFO","msg":"posture read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"us-east-1","duration_ms":777,"coverage_pages":4,"finding_pages":9,"rows":55,"sdk_retries":1,"outcome":"ok","stop_reason":"","error_code":""}` + "\n")
		if int64(bigStderr.Len()) <= defaultStderrLimitBytes {
			t.Fatalf("test setup error: stderr len %d must exceed %d", bigStderr.Len(), defaultStderrLimitBytes)
		}
		runner := OCIRunner{
			ImageRef: ociTestDigest,
			exec: func(_ context.Context, _ string, _ []string, _ []byte, stdout, stderr io.Writer) error {
				_, _ = stdout.Write([]byte(`{"protocol_version":"` + sdkcollector.ProtocolVersionV1Alpha1 + `","state":"complete"}`))
				_, _ = io.WriteString(stderr, bigStderr.String())
				return nil
			},
		}
		call, err := runner.RunPagedCollector(context.Background(), req)
		if err != nil {
			t.Fatalf("RunPagedCollector() error = %v", err)
		}
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: int64(repeatCount) * 10}},
			Posture:  &AWSPostureReadFigures{DurationMS: 777, CoveragePages: 4, FindingPages: 9, Rows: 55},
		}
		if !reflect.DeepEqual(call.AWSReadTimings, want) {
			t.Fatalf("AWSReadTimings = %#v, want %#v", call.AWSReadTimings, want)
		}
	})

	t.Run("non-AWS source drops runner-injected AWSReadTimings at status gate", func(t *testing.T) {
		t.Parallel()
		item := testWorkItem()
		result := baseResult(item, sdkcollector.ResultComplete)
		recorder := &recordingResultRecorder{}
		source := mustNewSource(t, figuresPagedRunner{call: CallResult{
			Result:         result,
			AWSReadTimings: &AWSReadTimings{Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 42}}},
		}}, recorder)
		if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%t err=%v, want true nil", ok, err)
		}
		if len(recorder.results) != 1 {
			t.Fatalf("results = %d, want 1", len(recorder.results))
		}
		if recorder.results[0].Origin != ResultOriginSDK || recorder.results[0].AWSReadTimings != nil {
			t.Fatalf("non-aws result = %+v, want ResultOriginSDK with nil AWSReadTimings", recorder.results[0])
		}
	})
}
