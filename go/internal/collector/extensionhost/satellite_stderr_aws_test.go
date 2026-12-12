// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"io"
	"math"
	"reflect"
	"strings"
	"testing"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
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

// TestAWSTimingScannerUnterminatedFinalLine proves Timings() flushes a valid
// trailing line without a terminating newline (both service read and posture
// read, plus an unterminated oversize prefilter-matched line) and remains
// idempotent across repeated Timings() calls.
func TestAWSTimingScannerUnterminatedFinalLine(t *testing.T) {
	t.Parallel()

	t.Run("service read without trailing newline", func(t *testing.T) {
		t.Parallel()
		scanner := newAWSTimingStderrScanner()
		_, _ = io.WriteString(scanner, `{"msg":"service read","service":"ec2","duration_ms":123}`)
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 123}},
		}
		if got := scanner.Timings(); !reflect.DeepEqual(got, want) {
			t.Fatalf("first Timings() = %#v, want %#v", got, want)
		}
		if got := scanner.Timings(); !reflect.DeepEqual(got, want) {
			t.Fatalf("second Timings() = %#v, want %#v", got, want)
		}
	})

	t.Run("posture read without trailing newline", func(t *testing.T) {
		t.Parallel()
		scanner := newAWSTimingStderrScanner()
		_, _ = io.WriteString(scanner, `{"msg":"service read","service":"ec2","duration_ms":50}`+"\n"+
			`{"msg":"posture read","service":"inspector2","duration_ms":420,"coverage_pages":2,"finding_pages":5,"rows":19}`)
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 50}},
			Posture: &AWSPostureReadFigures{
				DurationMS:    420,
				CoveragePages: 2,
				FindingPages:  5,
				Rows:          19,
			},
		}
		if got := scanner.Timings(); !reflect.DeepEqual(got, want) {
			t.Fatalf("Timings() = %#v, want %#v", got, want)
		}
	})

	t.Run("oversize prefilter-matched line without trailing newline", func(t *testing.T) {
		t.Parallel()
		scanner := newAWSTimingStderrScanner()
		_, _ = io.WriteString(scanner, `{"msg":"service read","service":"ec2","duration_ms":10,"account_id":"`+strings.Repeat("a", maxStderrRecordBytes)+`"}`)
		want := &AWSReadTimings{DroppedRecords: 1}
		if got := scanner.Timings(); !reflect.DeepEqual(got, want) {
			t.Fatalf("Timings() = %#v, want %#v", got, want)
		}
	})
}

// TestAWSTimingScannerTerminalAfterTimings proves Timings() seals the scanner
// as a terminal snapshot: subsequent Write calls return (len(p), nil) without
// mutating services, posture, dropped counts, or truncation on later Timings()
// calls.
func TestAWSTimingScannerTerminalAfterTimings(t *testing.T) {
	t.Parallel()

	t.Run("writes after non-empty Timings do not mutate snapshot", func(t *testing.T) {
		t.Parallel()
		scanner := newBoundedAWSTimingStderrScanner(256, 4)
		_, _ = io.WriteString(scanner, `{"msg":"service read","service":"ec2","duration_ms":10}`+"\n")
		first := scanner.Timings()
		want := &AWSReadTimings{
			Services: []AWSServiceReadTiming{{Service: "ec2", DurationMS: 10}},
		}
		if !reflect.DeepEqual(first, want) {
			t.Fatalf("first Timings() = %#v, want %#v", first, want)
		}

		postWrites := []string{
			`{"msg":"service read","service":"iam","duration_ms":99}` + "\n",
			`{"msg":"posture read","service":"inspector2","duration_ms":50,"coverage_pages":1,"finding_pages":1}` + "\n",
			`{"msg":"service read","service":"ec2","duration_ms":"bad"}` + "\n",
			strings.Repeat("x", 512) + "\n",
		}
		for _, payload := range postWrites {
			n, err := scanner.Write([]byte(payload))
			if err != nil || n != len(payload) {
				t.Fatalf("post-Timings Write(%d bytes) = (%d, %v), want (%d, nil)", len(payload), n, err, len(payload))
			}
		}

		second := scanner.Timings()
		if !reflect.DeepEqual(second, want) {
			t.Fatalf("second Timings() after post-Timings writes = %#v, want %#v", second, want)
		}
	})

	t.Run("writes after empty Timings stay nil", func(t *testing.T) {
		t.Parallel()
		scanner := newAWSTimingStderrScanner()
		if first := scanner.Timings(); first != nil {
			t.Fatalf("first Timings() = %#v, want nil", first)
		}
		payload := []byte(`{"msg":"service read","service":"ec2","duration_ms":77}` + "\n")
		n, err := scanner.Write(payload)
		if err != nil || n != len(payload) {
			t.Fatalf("post-Timings Write() = (%d, %v), want (%d, nil)", n, err, len(payload))
		}
		if second := scanner.Timings(); second != nil {
			t.Fatalf("second Timings() after post-Timings write = %#v, want nil", second)
		}
	})
}
