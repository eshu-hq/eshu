// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/cli/apierr"
)

type commandExitError struct {
	message string
	code    int
}

func (e commandExitError) Error() string {
	return e.message
}

func (e commandExitError) ExitCode() int {
	if e.code == 0 {
		return 1
	}
	return e.code
}

// traceExitCode maps canonical Eshu API envelope error codes to deterministic
// process exit codes for component API commands and the #8874 wire-parity
// contract.
func traceExitCode(code string) int {
	switch strings.TrimSpace(code) {
	case "ambiguous":
		return 3
	case "index_building", "stale":
		return 4
	case "capability_degraded", "partial":
		return 5
	case "unsupported_capability":
		return 6
	case "invalid_argument", "not_found", "scope_not_found":
		return 2
	default:
		return 1
	}
}

// traceErrorCodeFromTransport classifies a failed API call for component API
// commands through the apierr.HTTPStatusError boundary.
func traceErrorCodeFromTransport(err error) string {
	if err != nil && strings.Contains(err.Error(), "connection refused") {
		return "backend_unavailable"
	}
	if err != nil && strings.Contains(err.Error(), "request failed") {
		return "backend_unavailable"
	}
	if status, ok := apierr.StatusCode(err); ok {
		switch status {
		case 400:
			return "invalid_argument"
		case 404:
			return "not_found"
		case 501:
			return "unsupported_capability"
		case 503:
			return "backend_unavailable"
		default:
			return "api_error"
		}
	}
	return "api_error"
}
