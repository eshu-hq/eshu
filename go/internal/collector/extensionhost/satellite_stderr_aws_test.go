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

func parseAWSReadTimings(stderr []byte) *AWSReadTimings {
	scanner := newAWSTimingStderrScanner()
	_, _ = scanner.Write(stderr)
	return scanner.Timings()
}

// awsTimingsStderr mirrors the production slog JSON lines emitted by
// eshu-collector-aws-cloud (internal/live/collect_read.go and
// internal/live/inspector2_posture_tail.go, including #112 sdk_retries and
// #108 cycle_* posture fields), laced with non-timing collector lines, two
// hostile prefilter-matched lines, and sentinel strings that must never reach
// host logs.
func awsTimingsStderr() string {
	return strings.Join([]string{
		"panic: open " + relayPathSentinel,
		`{"time":"2026-12-12T16:00:01Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ec2","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":1420,"sdk_retries":0,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:02Z","level":"WARN","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ec2","region":"` + awsRegionSentinel + `","pass":"end_of_pass_retry","duration_ms":730,"sdk_retries":2,"outcome":"throttled","error_code":"` + awsErrorCodeSentinel + `"}`,
		`{"time":"2026-12-12T16:00:03Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"iam","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":310,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:04Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":45200,"sdk_retries":1,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:05Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ssm_host_inventory","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":900,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:00:06Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"trustedadvisor","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":400,"outcome":"ok","error_code":""}`,
		// Two hostile prefilter-matched lines that must be dropped whole and counted in DroppedRecords.
		`{"time":"2026-12-12T16:00:07Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"s3","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":55,"outcome":"ok","error_code":"","token":"` + relayTokenSentinel + `"}`,
		`{"time":"2026-12-12T16:00:08Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"totally_unknown_svc","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":999,"outcome":"ok","error_code":""}`,
		// Non-timing AWS collector diagnostic lines (ignored cleanly; not counted as dropped).
		`{"time":"2026-12-12T16:00:09Z","level":"WARN","msg":"claim budget exhausted during service read","account_id":"` + awsAccountSentinel + `","service":"rds","region":"` + awsRegionSentinel + `","pass":"initial","service_in_flight":"rds"}`,
		`{"time":"2026-12-12T16:00:10Z","level":"WARN","msg":"posture read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"` + awsRegionSentinel + `","duration_ms":8500,"coverage_pages":12,"finding_pages":45,"rows":320,"sdk_retries":3,"outcome":"truncated","stop_reason":"deadline","error_code":"` + awsErrorCodeSentinel + `","cycle_type":"incremental","cycle_slice_rows":320,"cycle_shard_rows":640,"cycle_claims":2,"cycle_age_seconds":900,"cycle_complete":false}`,
	}, "\n") + "\n"
}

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

// TestParseAWSReadTimingsProductionRecords proves production service read and
// posture read lines (including collector-aws#112 sdk_retries and #108 cycle_*
// posture fields) parse, aggregate across regions/retries, accept zero values,
// sort deterministically, saturate on overflow, count dropped prefilter-matched
// records, and cover the full static AWS vocabulary (eshu-hq/eshu#12630).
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
		DroppedRecords: 2,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseAWSReadTimings() = %#v, want %#v", got, want)
	}

	// Chunked writes (1 byte and odd chunks) must match single-buffer parsing.
	chunked := newAWSTimingStderrScanner()
	rawBytes := []byte(awsTimingsStderr())
	for i := 0; i < len(rawBytes); i += 7 {
		end := min(i+7, len(rawBytes))
		if _, err := chunked.Write(rawBytes[i:end]); err != nil {
			t.Fatalf("chunked.Write() error = %v", err)
		}
	}
	if gotChunked := chunked.Timings(); !reflect.DeepEqual(gotChunked, want) {
		t.Fatalf("chunked scanner = %#v, want %#v", gotChunked, want)
	}

	// Exact collector-aws#112 (sdk_retries) and collector-aws#108 (posture
	// cycle_*) slog JSON shapes with zero values must parse cleanly with zero
	// dropped records.
	collectorV2Stderr := strings.Join([]string{
		`{"time":"2026-12-12T16:01:01Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"ec2","region":"` + awsRegionSentinel + `","pass":"initial","duration_ms":0,"sdk_retries":0,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:01:02Z","level":"INFO","msg":"service read","account_id":"` + awsAccountSentinel + `","service":"s3","region":"` + awsRegionSentinel + `","pass":"end_of_pass_retry","duration_ms":245,"sdk_retries":3,"outcome":"ok","error_code":""}`,
		`{"time":"2026-12-12T16:01:03Z","level":"INFO","msg":"posture read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"` + awsRegionSentinel + `","duration_ms":0,"coverage_pages":0,"finding_pages":0,"rows":0,"sdk_retries":2,"outcome":"ok","stop_reason":"","error_code":"","cycle_type":"incremental","cycle_slice_rows":0,"cycle_shard_rows":128,"cycle_claims":4,"cycle_age_seconds":3600,"cycle_complete":true}`,
		`{"time":"2026-12-12T16:01:04Z","level":"WARN","msg":"posture read","account_id":"` + awsAccountSentinel + `","service":"inspector2","region":"` + awsRegionSentinel + `","duration_ms":910,"coverage_pages":3,"finding_pages":7,"rows":42,"sdk_retries":1,"outcome":"truncated","stop_reason":"deadline","error_code":"` + awsErrorCodeSentinel + `","cycle_type":"full","cycle_slice_rows":42,"cycle_shard_rows":170,"cycle_claims":5,"cycle_age_seconds":4200,"cycle_complete":false}`,
	}, "\n") + "\n"
	gotV2 := parseAWSReadTimings([]byte(collectorV2Stderr))
	wantV2 := &AWSReadTimings{
		Services: []AWSServiceReadTiming{
			{Service: "ec2", DurationMS: 0},
			{Service: "s3", DurationMS: 245},
		},
		Posture: &AWSPostureReadFigures{
			DurationMS:    910,
			CoveragePages: 3,
			FindingPages:  7,
			Rows:          42,
		},
	}
	if !reflect.DeepEqual(gotV2, wantV2) {
		t.Fatalf("collector #112/#108 shapes = %#v, want %#v", gotV2, wantV2)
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
// float, string, bool, null, overflow, object/array), non-string context value,
// missing required key, unknown or non-inspector2 posture service, malformed
// JSON, trailing junk, or oversize record is dropped whole, and prefilter-
// matched drops increment DroppedRecords.
func TestParseAWSReadTimingsDropsHostileLines(t *testing.T) {
	t.Parallel()

	// Non-matching lines produce nil (no valid timings, no drops, no truncation).
	nonMatching := map[string]string{
		"empty":                                  "",
		"plain non-json line":                    "panic: something\n",
		"unrelated json line":                    `{"msg":"other","service":"ec2","duration_ms":10}` + "\n",
		"claim budget exhausted line not timing": `{"msg":"claim budget exhausted during service read","service":"ec2","service_in_flight":"ec2"}` + "\n",
	}
	for name, stderr := range nonMatching {
		t.Run("ignore_"+name, func(t *testing.T) {
			t.Parallel()
			if got := parseAWSReadTimings([]byte(stderr)); got != nil {
				t.Fatalf("parseAWSReadTimings() = %#v, want nil", got)
			}
		})
	}

	// Prefilter-matched hostile lines are dropped whole and counted in DroppedRecords.
	droppedCases := map[string]string{
		"service read unknown key":             `{"msg":"service read","service":"ec2","duration_ms":10,"secret":"nope"}` + "\n",
		"service read posture-only key":        `{"msg":"service read","service":"ec2","duration_ms":10,"coverage_pages":1}` + "\n",
		"service read stop_reason key":         `{"msg":"service read","service":"ec2","duration_ms":10,"stop_reason":""}` + "\n",
		"service read cycle_type forbidden":    `{"msg":"service read","service":"ec2","duration_ms":10,"cycle_type":"full"}` + "\n",
		"service read cycle_slice_rows forbid": `{"msg":"service read","service":"ec2","duration_ms":10,"cycle_slice_rows":1}` + "\n",
		"service read cycle_shard_rows forbid": `{"msg":"service read","service":"ec2","duration_ms":10,"cycle_shard_rows":1}` + "\n",
		"service read cycle_claims forbidden":  `{"msg":"service read","service":"ec2","duration_ms":10,"cycle_claims":1}` + "\n",
		"service read cycle_age_secs forbid":   `{"msg":"service read","service":"ec2","duration_ms":10,"cycle_age_seconds":1}` + "\n",
		"service read cycle_complete forbid":   `{"msg":"service read","service":"ec2","duration_ms":10,"cycle_complete":true}` + "\n",
		"service read case-variant key":        `{"msg":"service read","service":"ec2","Duration_MS":10}` + "\n",
		"service read duplicate key":           `{"msg":"service read","service":"ec2","duration_ms":10,"duration_ms":20}` + "\n",
		"service read duplicate msg":           `{"msg":"service read","msg":"service read","service":"ec2","duration_ms":10}` + "\n",
		"service read duplicate region":        `{"msg":"service read","service":"ec2","duration_ms":10,"region":"us-east-1","region":"us-west-2"}` + "\n",
		"service read duplicate service":       `{"msg":"service read","service":"ec2","service":"iam","duration_ms":10}` + "\n",
		"service read duplicate sdk_retries":   `{"msg":"service read","service":"ec2","duration_ms":10,"sdk_retries":1,"sdk_retries":2}` + "\n",
		"service read negative sdk_retries":    `{"msg":"service read","service":"ec2","duration_ms":10,"sdk_retries":-1}` + "\n",
		"service read string sdk_retries":      `{"msg":"service read","service":"ec2","duration_ms":10,"sdk_retries":"1"}` + "\n",
		"service read unknown service":         `{"msg":"service read","service":"not_a_real_aws_service","duration_ms":10}` + "\n",
		"service read uppercase service":       `{"msg":"service read","service":"EC2","duration_ms":10}` + "\n",
		"service read empty service":           `{"msg":"service read","service":"","duration_ms":10}` + "\n",
		"service read null service":            `{"msg":"service read","service":null,"duration_ms":10}` + "\n",
		"service read int service":             `{"msg":"service read","service":42,"duration_ms":10}` + "\n",
		"service read missing service":         `{"msg":"service read","duration_ms":10}` + "\n",
		"service read missing duration_ms":     `{"msg":"service read","service":"ec2"}` + "\n",
		"service read negative duration_ms":    `{"msg":"service read","service":"ec2","duration_ms":-1}` + "\n",
		"service read leading zero duration":   `{"msg":"service read","service":"ec2","duration_ms":01}` + "\n",
		"service read float duration_ms":       `{"msg":"service read","service":"ec2","duration_ms":1.5}` + "\n",
		"service read dot-zero float":          `{"msg":"service read","service":"ec2","duration_ms":1.0}` + "\n",
		"service read exponent float":          `{"msg":"service read","service":"ec2","duration_ms":1e3}` + "\n",
		"service read string duration_ms":      `{"msg":"service read","service":"ec2","duration_ms":"10"}` + "\n",
		"service read bool duration_ms":        `{"msg":"service read","service":"ec2","duration_ms":true}` + "\n",
		"service read null duration_ms":        `{"msg":"service read","service":"ec2","duration_ms":null}` + "\n",
		"service read overflow duration_ms":    `{"msg":"service read","service":"ec2","duration_ms":9223372036854775808}` + "\n",
		"service read huge overflow":           `{"msg":"service read","service":"ec2","duration_ms":99999999999999999999999}` + "\n",
		"service read object duration_ms":      `{"msg":"service read","service":"ec2","duration_ms":{}}` + "\n",
		"service read array duration_ms":       `{"msg":"service read","service":"ec2","duration_ms":[]}` + "\n",
		"service read int time":                `{"msg":"service read","service":"ec2","duration_ms":10,"time":123}` + "\n",
		"service read bool level":              `{"msg":"service read","service":"ec2","duration_ms":10,"level":true}` + "\n",
		"service read null account_id":         `{"msg":"service read","service":"ec2","duration_ms":10,"account_id":null}` + "\n",
		"service read array region":            `{"msg":"service read","service":"ec2","duration_ms":10,"region":[]}` + "\n",
		"service read object pass":             `{"msg":"service read","service":"ec2","duration_ms":10,"pass":{}}` + "\n",
		"service read int outcome":             `{"msg":"service read","service":"ec2","duration_ms":10,"outcome":0}` + "\n",
		"service read int error_code":          `{"msg":"service read","service":"ec2","duration_ms":10,"error_code":500}` + "\n",
		"service read trailing garbage":        `{"msg":"service read","service":"ec2","duration_ms":10} trailing` + "\n",
		"service read truncated json":          `{"msg":"service read","service":"ec2","duration_ms":10` + "\n",
		"posture read unknown key":             `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"extra":1}` + "\n",
		"posture read pass key":                `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"pass":"initial"}` + "\n",
		"posture read duplicate msg":           `{"msg":"posture read","msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read non-inspector2 service":  `{"msg":"posture read","service":"ec2","duration_ms":10,"coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read unknown service":         `{"msg":"posture read","service":"bogus","duration_ms":10,"coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read null service":            `{"msg":"posture read","service":null,"duration_ms":10,"coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read missing coverage_pages":  `{"msg":"posture read","duration_ms":10,"finding_pages":2}` + "\n",
		"posture read missing finding_pages":   `{"msg":"posture read","duration_ms":10,"coverage_pages":1}` + "\n",
		"posture read missing duration_ms":     `{"msg":"posture read","coverage_pages":1,"finding_pages":2}` + "\n",
		"posture read negative coverage_pages": `{"msg":"posture read","duration_ms":10,"coverage_pages":-1,"finding_pages":2}` + "\n",
		"posture read float finding_pages":     `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2.5}` + "\n",
		"posture read string rows":             `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"rows":"5"}` + "\n",
		"posture read null rows":               `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"rows":null}` + "\n",
		"posture read bool coverage_pages":     `{"msg":"posture read","duration_ms":10,"coverage_pages":false,"finding_pages":2}` + "\n",
		"posture read overflow finding_pages":  `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":9223372036854775808}` + "\n",
		"posture read bool stop_reason":        `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"stop_reason":false}` + "\n",
		"posture read int cycle_type":          `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"cycle_type":1}` + "\n",
		"posture read string cycle_complete":   `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"cycle_complete":"true"}` + "\n",
		"posture read null cycle_complete":     `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"cycle_complete":null}` + "\n",
		"posture read negative cycle_claims":   `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"cycle_claims":-1}` + "\n",
		"posture read float cycle_age_seconds": `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"cycle_age_seconds":1.5}` + "\n",
		"posture read duplicate cycle_type":    `{"msg":"posture read","duration_ms":10,"coverage_pages":1,"finding_pages":2,"cycle_type":"a","cycle_type":"b"}` + "\n",
		"oversize line skipped":                `{"msg":"service read","service":"ec2","duration_ms":10,"account_id":"` + strings.Repeat("a", maxStderrRecordBytes) + `"}` + "\n",
	}
	for name, stderr := range droppedCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want := &AWSReadTimings{DroppedRecords: 1}
			if got := parseAWSReadTimings([]byte(stderr)); !reflect.DeepEqual(got, want) {
				t.Fatalf("parseAWSReadTimings() = %#v, want %#v", got, want)
			}
		})
	}
}

// TestAWSTimingScannerCapsAndTruncation proves the streaming scanner enforces
// both byte (512 KiB) and line (2,048) bounds, signals Truncated when exceeded,
// and does not false-trigger at the exact boundary or miscount a cut-off line
// as a dropped record.
func TestAWSTimingScannerCapsAndTruncation(t *testing.T) {
	t.Parallel()

	t.Run("byte cap exceeded marks truncated without false drop", func(t *testing.T) {
		t.Parallel()
		line := `{"msg":"service read","service":"ec2","duration_ms":10}` + "\n"
		// Exceed maxAWSTimingScanBytes with valid lines plus a partial cut-off line.
		scanner := newBoundedAWSTimingStderrScanner(int64(len(line)*2+10), maxAWSTimingScanLines)
		_, _ = io.WriteString(scanner, strings.Repeat(line, 4))
		got := scanner.Timings()
		want := &AWSReadTimings{
			Services:  []AWSServiceReadTiming{{Service: "ec2", DurationMS: 20}},
			Truncated: true,
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("byte-capped timings = %#v, want %#v", got, want)
		}
	})

	t.Run("exact byte cap is not truncated", func(t *testing.T) {
		t.Parallel()
		line := `{"msg":"service read","service":"ec2","duration_ms":10}` + "\n"
		scanner := newBoundedAWSTimingStderrScanner(int64(len(line)*2), maxAWSTimingScanLines)
		_, _ = io.WriteString(scanner, strings.Repeat(line, 2))
		got := scanner.Timings()
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 20}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("exact byte cap timings = %#v, want %#v", got, want)
		}
	})

	t.Run("line cap exceeded marks truncated", func(t *testing.T) {
		t.Parallel()
		// 2,048 filler lines followed by a 2,049th line exceeds maxAWSTimingScanLines.
		payload := strings.Repeat("x\n", maxAWSTimingScanLines) + `{"msg":"service read","service":"ec2","duration_ms":10}` + "\n"
		got := parseAWSReadTimings([]byte(payload))
		want := &AWSReadTimings{Truncated: true}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("line-capped timings = %#v, want %#v", got, want)
		}
	})

	t.Run("exact line cap is not truncated", func(t *testing.T) {
		t.Parallel()
		payload := strings.Repeat("x\n", maxAWSTimingScanLines-1) + `{"msg":"service read","service":"ec2","duration_ms":10}` + "\n"
		got := parseAWSReadTimings([]byte(payload))
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 10}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("exact line cap timings = %#v, want %#v", got, want)
		}
	})

	t.Run("production 512 KiB byte cap marks truncated", func(t *testing.T) {
		t.Parallel()
		// Pad each line near 1 KiB so 513 lines exceed 512 KiB while staying well under 2,048 lines.
		pad := strings.Repeat("p", 1020) + "\n"
		payload := strings.Repeat(pad, maxAWSTimingScanBytes/len(pad)+2) + `{"msg":"service read","service":"ec2","duration_ms":10}` + "\n"
		got := parseAWSReadTimings([]byte(payload))
		want := &AWSReadTimings{Truncated: true}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("512 KiB cap timings = %#v, want %#v", got, want)
		}
	})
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

// TestAWSTimingsOCIRunnerHostVerdictAndPagination proves OCI runner parity,
// streaming >64 KiB capture, non-AWS gating at both runner and status.go,
// post-relay host-verdict suppression, v1alpha3 multi-page merge with
// saturation, and continuation verdict replacement.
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
