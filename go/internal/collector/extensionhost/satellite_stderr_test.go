// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
)

const figuresLine = `{"component":"image","analyzer":"image","state":"terminal","failure_class":"input_limit_exceeded","inflated_bytes":34359738369,"budget_bytes":34359738368,"compressed_bytes":1077449478}`

func TestParseInputLimitFigures(t *testing.T) {
	t.Parallel()

	want := InputLimitFigures{InflatedBytes: 34359738369, BudgetBytes: 34359738368, CompressedBytes: 1077449478}
	tests := []struct {
		name   string
		stderr string
		want   *InputLimitFigures
	}{
		{name: "empty", stderr: ""},
		{name: "plain log line without figures", stderr: `{"component":"image","state":"complete","facts":3}` + "\n"},
		{name: "figures line", stderr: figuresLine + "\n", want: &want},
		{name: "figures line without trailing newline", stderr: figuresLine, want: &want},
		{
			name:   "unknown keys are ignored, never relayed",
			stderr: `{"path":"/private/rootfs","image":"registry.example/app@sha256:dead","inflated_bytes":5,"budget_bytes":4,"compressed_bytes":1}` + "\n",
			want:   &InputLimitFigures{InflatedBytes: 5, BudgetBytes: 4, CompressedBytes: 1},
		},
		{name: "non-json lines are skipped", stderr: "panic: /private/rootfs\n" + figuresLine + "\ngoroutine 1\n", want: &want},
		{
			name:   "last figures line wins",
			stderr: `{"inflated_bytes":1,"budget_bytes":2,"compressed_bytes":3}` + "\n" + figuresLine + "\n",
			want:   &want,
		},
		{name: "string figure is rejected", stderr: `{"inflated_bytes":"5","budget_bytes":4,"compressed_bytes":1}` + "\n"},
		{name: "fractional figure is rejected", stderr: `{"inflated_bytes":5.5,"budget_bytes":4,"compressed_bytes":1}` + "\n"},
		{name: "negative figure is rejected", stderr: `{"inflated_bytes":-5,"budget_bytes":4,"compressed_bytes":1}` + "\n"},
		{name: "overflowing figure is rejected", stderr: `{"inflated_bytes":9223372036854775808,"budget_bytes":4,"compressed_bytes":1}` + "\n"},
		{name: "partial triple is rejected", stderr: `{"inflated_bytes":5,"budget_bytes":4}` + "\n"},
		{name: "null figure is rejected", stderr: `{"inflated_bytes":null,"budget_bytes":4,"compressed_bytes":1}` + "\n"},
		{
			name:   "a later bad line does not erase an earlier good one",
			stderr: figuresLine + "\n" + `{"inflated_bytes":"x","budget_bytes":1,"compressed_bytes":1}` + "\n",
			want:   &want,
		},
		{name: "oversize line is skipped", stderr: `{"pad":"` + strings.Repeat("x", maxStderrRecordBytes) + `","inflated_bytes":5,"budget_bytes":4,"compressed_bytes":1}` + "\n"},
		{name: "scan window stops at the bound", stderr: strings.Repeat("x\n", maxScannedStderrBytes/2) + figuresLine + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := parseInputLimitFigures([]byte(tt.stderr))
			switch {
			case tt.want == nil && got != nil:
				t.Fatalf("parseInputLimitFigures() = %+v, want nil", *got)
			case tt.want != nil && got == nil:
				t.Fatalf("parseInputLimitFigures() = nil, want %+v", *tt.want)
			case tt.want != nil && *got != *tt.want:
				t.Fatalf("parseInputLimitFigures() = %+v, want %+v", *got, *tt.want)
			}
		})
	}
}

// BenchmarkAttachStderrFigures measures the per-call relay cost: a complete
// call (the success path, no parse), a terminal call with the typical one-line
// stderr record, a full default stderr buffer of non-matching lines (the
// prefilter skips them, so the cheapest full scan), and the real worst cases:
// lines that carry "inflated_bytes" but fail Unmarshal, which pay a JSON decode
// per line.
func BenchmarkAttachStderrFigures(b *testing.B) {
	typical := []byte(figuresLine + "\n")
	noMatch := []byte(strings.Repeat(`{"component":"image","state":"terminal","page":0,"facts":0}`+"\n", maxScannedStderrBytes/62))
	// Short lines that pass the prefilter and fail Unmarshal: the most
	// decodes the 64 KiB scan bound allows.
	badShort := []byte(strings.Repeat(`{"inflated_bytes":"x"}`+"\n", maxScannedStderrBytes/23))
	// Lines just under the per-line cap that pass the prefilter and fail
	// Unmarshal after a long decode.
	badLong := []byte(strings.Repeat(
		`{"inflated_bytes":"x","pad":"`+strings.Repeat("p", maxStderrRecordBytes-64)+`"}`+"\n",
		maxScannedStderrBytes/maxStderrRecordBytes))
	cases := []struct {
		name   string
		state  sdkcollector.ResultState
		stderr []byte
	}{
		{"complete", sdkcollector.ResultComplete, typical},
		{"terminal_typical", sdkcollector.ResultTerminal, typical},
		{"terminal_full_buffer_no_match", sdkcollector.ResultTerminal, noMatch},
		{"terminal_full_buffer_bad_json_short_lines", sdkcollector.ResultTerminal, badShort},
		{"terminal_full_buffer_bad_json_long_lines", sdkcollector.ResultTerminal, badLong},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			call := CallResult{Result: sdkcollector.Result{State: tc.state}}
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.stderr)))
			for i := 0; i < b.N; i++ {
				_ = attachStderrFigures(call, tc.stderr)
			}
		})
	}
}

// BenchmarkAWSTimingStderrScanner measures the streaming AWS timing scanner
// cost across a typical single-claim stderr stream, a >64 KiB multi-region
// stream with trailing posture read, a full 512 KiB non-matching stream, a
// 2,048-line short hostile stream, and a full 512 KiB / 2,048-line hostile
// stream where every ~255-byte JSON line decodes all valid context keys before
// failing strict validation on the last key.
func BenchmarkAWSTimingStderrScanner(b *testing.B) {
	typical := []byte(awsTimingsStderr())
	svcLine := `{"time":"2026-12-12T16:00:01Z","level":"INFO","msg":"service read","account_id":"111122223333","service":"ec2","region":"us-east-1","pass":"initial","duration_ms":142,"sdk_retries":0,"outcome":"ok","error_code":""}` + "\n"
	large := []byte(strings.Repeat(svcLine, 500) + `{"time":"2026-12-12T16:00:02Z","level":"INFO","msg":"posture read","account_id":"111122223333","service":"inspector2","region":"us-east-1","duration_ms":850,"coverage_pages":4,"finding_pages":9,"rows":55,"sdk_retries":1,"outcome":"ok","stop_reason":"","error_code":""}` + "\n")
	noMatchLine := `{"time":"2026-12-12T16:00:01Z","level":"INFO","msg":"aws scan heartbeat","service":"ec2","region":"us-east-1","pad":"` + strings.Repeat("p", 160) + `"}` + "\n"
	noMatch := []byte(strings.Repeat(noMatchLine, maxAWSTimingScanLines))
	hostileShort := []byte(strings.Repeat(`{"msg":"service read","service":"ec2","duration_ms":"x"}`+"\n", maxAWSTimingScanLines))
	hostilePrefix := `{"time":"2026-12-12T16:00:01Z","level":"INFO","msg":"service read","account_id":"111122223333","service":"ec2","region":"us-east-1","pass":"initial","sdk_retries":0,"outcome":"ok","error_code":"`
	hostileSuffix := `","duration_ms":"x"}` + "\n"
	hostilePadLen := maxAWSTimingScanBytes/maxAWSTimingScanLines - len(hostilePrefix) - len(hostileSuffix)
	hostileFullCapLine := hostilePrefix + strings.Repeat("e", hostilePadLen) + hostileSuffix
	hostileFullCap := []byte(strings.Repeat(hostileFullCapLine, maxAWSTimingScanLines))
	cases := []struct {
		name   string
		stderr []byte
	}{
		{"typical", typical},
		{"large_multi_region_100k", large},
		{"full_cap_no_match", noMatch},
		{"full_cap_hostile_short_lines", hostileShort},
		{"full_cap_hostile_512k_last_key", hostileFullCap},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.stderr)))
			for i := 0; i < b.N; i++ {
				s := newAWSTimingStderrScanner()
				_, _ = s.Write(tc.stderr)
				_ = s.Timings()
			}
		})
	}
}
