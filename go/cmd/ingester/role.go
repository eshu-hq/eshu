// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"strings"
)

// ingesterRoleEnv selects which runners the ingester starts when --role is
// absent. The standalone eshu-projector and eshu-collector-git binaries were
// folded into this binary in the Wave 2 pure-Go core excision: --role=project
// replaces eshu-projector and --role=collect replaces eshu-collector-git.
const ingesterRoleEnv = "ESHU_INGESTER_ROLE"

// ingesterRole names the subset of ingester runners one process hosts.
type ingesterRole string

const (
	ingesterRoleAll     ingesterRole = "all"
	ingesterRoleCollect ingesterRole = "collect"
	ingesterRoleProject ingesterRole = "project"
)

// includesCollector reports whether the git collector service runs.
func (r ingesterRole) includesCollector() bool {
	return r == ingesterRoleAll || r == ingesterRoleCollect
}

// includesProjector reports whether the projector service runs.
func (r ingesterRole) includesProjector() bool {
	return r == ingesterRoleAll || r == ingesterRoleProject
}

// resolveIngesterRole resolves the process role fail-closed: --role wins
// over ESHU_INGESTER_ROLE, which wins over the all default. An unknown or
// empty value from either source is a startup error, never a silent
// fallback to all, so a typo cannot start runners the operator turned off.
func resolveIngesterRole(args []string, getenv func(string) string) (ingesterRole, error) {
	if raw, found, err := ingesterRoleFlagValue(args); err != nil {
		return "", err
	} else if found {
		return parseIngesterRole(raw, "--role")
	}
	if getenv != nil {
		if raw := strings.TrimSpace(getenv(ingesterRoleEnv)); raw != "" {
			return parseIngesterRole(raw, ingesterRoleEnv)
		}
	}
	return ingesterRoleAll, nil
}

// ingesterRoleFlagValue extracts --role=value or --role value from args.
// Other arguments pass through untouched: the binary historically ignored
// non-version arguments, and only the role value is validated here.
func ingesterRoleFlagValue(args []string) (string, bool, error) {
	for i, arg := range args {
		switch {
		case arg == "--role":
			if i+1 >= len(args) {
				return "", true, fmt.Errorf("ingester role: --role requires a value (collect, project, or all)")
			}
			return args[i+1], true, nil
		case strings.HasPrefix(arg, "--role="):
			return strings.TrimPrefix(arg, "--role="), true, nil
		}
	}
	return "", false, nil
}

func parseIngesterRole(raw string, source string) (ingesterRole, error) {
	switch role := ingesterRole(strings.TrimSpace(raw)); role {
	case ingesterRoleAll, ingesterRoleCollect, ingesterRoleProject:
		return role, nil
	default:
		return "", fmt.Errorf("ingester role: %s value %q is not collect, project, or all", source, raw)
	}
}
