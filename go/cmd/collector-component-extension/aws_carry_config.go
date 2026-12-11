// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
)

// envAWSCarryForwardMaxAge names the carry bound of the aws collector kind
// (#12471): how old a failed service's carried rows may be before the carry
// stops and they retract. A Go duration; unset means awscarry.DefaultMaxAge.
const envAWSCarryForwardMaxAge = "ESHU_AWS_CARRY_FORWARD_MAX_AGE"

// awsCarryMaxAge reads the carry bound from the environment. An unset or
// blank value is the 72h default; anything else must be a Go duration from
// awscarry.MinMaxAge through awscarry.MaxMaxAge inclusive. There is no value
// that disables the bound: zero, negative, and out-of-range values fail
// startup with an error that names the variable, so an unbounded carry can
// never be configured by accident.
func awsCarryMaxAge(getenv func(string) string) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(envAWSCarryForwardMaxAge))
	if raw == "" {
		return awscarry.DefaultMaxAge, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", envAWSCarryForwardMaxAge, err)
	}
	if value < awscarry.MinMaxAge || value > awscarry.MaxMaxAge {
		return 0, fmt.Errorf("%s %q is outside %s through %s; the bound cannot be disabled",
			envAWSCarryForwardMaxAge, raw, awscarry.MinMaxAge, awscarry.MaxMaxAge)
	}
	return value, nil
}
