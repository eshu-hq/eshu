// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package vulnconfig

import (
	"fmt"
	"strings"
)

const (
	derivedTargetPlanningModeRotating   = "rotating"
	derivedTargetPlanningModeSinglePass = "single_pass"
)

// ValidateDerivedTargetPlanningMode validates that raw is empty, "rotating", or "single_pass".
func ValidateDerivedTargetPlanningMode(raw string) error {
	switch strings.TrimSpace(raw) {
	case "", derivedTargetPlanningModeRotating, derivedTargetPlanningModeSinglePass:
		return nil
	default:
		return fmt.Errorf(`must be "rotating" or "single_pass"`)
	}
}
