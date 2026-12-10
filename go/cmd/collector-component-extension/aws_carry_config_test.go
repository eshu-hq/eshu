// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// noEnv is a getenv with nothing set.
func noEnv(string) string { return "" }

func carryEnv(value string) func(string) string {
	return func(key string) string {
		if key == envAWSCarryForwardMaxAge {
			return value
		}
		return ""
	}
}

// TestAWSCarryMaxAgeDefaultsAndAcceptsTheValidRange is proof P7: unset is the
// 72h default and the inclusive 1h..720h range is accepted.
func TestAWSCarryMaxAgeDefaultsAndAcceptsTheValidRange(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want time.Duration
	}{
		{raw: "", want: 72 * time.Hour},
		{raw: "   ", want: 72 * time.Hour},
		{raw: "1h", want: time.Hour},
		{raw: "60m", want: time.Hour},
		{raw: "36h30m", want: 36*time.Hour + 30*time.Minute},
		{raw: "168h", want: 168 * time.Hour},
		{raw: " 720h ", want: 720 * time.Hour},
	}
	for _, tc := range cases {
		got, err := awsCarryMaxAge(carryEnv(tc.raw))
		if err != nil || got != tc.want {
			t.Fatalf("awsCarryMaxAge(%q) = %v, %v; want %v", tc.raw, got, err, tc.want)
		}
	}
	if awscarry.DefaultMaxAge != 72*time.Hour {
		t.Fatalf("DefaultMaxAge = %v, want 72h", awscarry.DefaultMaxAge)
	}
}

// TestAWSCarryMaxAgeRejectsEveryOtherValueNamingTheVariable is proof P7: zero,
// negative, below 1h, above 720h, and garbage all fail startup, and the error
// names the variable. No value disables the bound.
func TestAWSCarryMaxAgeRejectsEveryOtherValueNamingTheVariable(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"0", "0s", "0h", "-1h", "-72h", "59m", "59m59s", "720h1s", "721h", "8760h", "garbage", "72", "72 hours", "off", "none", "false", "infinite"} {
		got, err := awsCarryMaxAge(carryEnv(raw))
		if err == nil {
			t.Fatalf("awsCarryMaxAge(%q) = %v, want a startup error", raw, got)
		}
		if !strings.Contains(err.Error(), envAWSCarryForwardMaxAge) {
			t.Fatalf("awsCarryMaxAge(%q) error %q does not name %s", raw, err, envAWSCarryForwardMaxAge)
		}
	}
}

// TestAWSCarryForwardReadsTheBoundForAWSOnly proves the variable is read by
// the aws kind alone: an invalid value fails an aws host at startup and is
// never looked at by any other kind, and an aws host builds a carrier from a
// valid or unset value.
func TestAWSCarryForwardReadsTheBoundForAWSOnly(t *testing.T) {
	t.Parallel()
	for _, kind := range []scope.CollectorKind{scope.CollectorVulnerabilityIntelligence, scope.CollectorKind("scorecard")} {
		got, err := awsCarryForward(kind, carryEnv("garbage"), &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil)
		if err != nil || got != nil {
			t.Fatalf("awsCarryForward(%s, invalid bound) = (%v, %v), want (nil, nil): non-aws kinds ignore it", kind, got, err)
		}
	}
	for _, raw := range []string{"0", "-1h", "59m", "721h", "garbage"} {
		carrier, err := awsCarryForward(scope.CollectorAWS, carryEnv(raw), &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil)
		if err == nil || carrier != nil || !strings.Contains(err.Error(), envAWSCarryForwardMaxAge) {
			t.Fatalf("awsCarryForward(aws, %q) = (%v, %v), want a startup error naming %s", raw, carrier, err, envAWSCarryForwardMaxAge)
		}
	}
	for raw, want := range map[string]time.Duration{"": 72 * time.Hour, "1h": time.Hour, "720h": 720 * time.Hour} {
		carrier, err := awsCarryForward(scope.CollectorAWS, carryEnv(raw), &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil)
		if err != nil || carrier == nil {
			t.Fatalf("awsCarryForward(aws, %q) = (%v, %v), want a carrier", raw, carrier, err)
		}
		if carrier.MaxAge() != want {
			t.Fatalf("awsCarryForward(aws, %q) bound = %v, want %v", raw, carrier.MaxAge(), want)
		}
	}
}
