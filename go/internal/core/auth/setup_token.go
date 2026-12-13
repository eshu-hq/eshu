// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"fmt"
	"os"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query"
)

const (
	// SetupTokenEnv holds an optional orchestrator-agnostic pre-shared first-run
	// setup token (issue #12776). Superseded by SetupTokenFileEnv when both are
	// set. Has zero effect once setup_completed_at is sealed.
	SetupTokenEnv = "ESHU_SETUP_TOKEN" // #nosec G101 -- environment variable name, not a credential
	// SetupTokenFileEnv holds the path to a file containing the trimmed
	// pre-shared first-run setup token (issue #12776). Takes precedence over
	// SetupTokenEnv when both are set.
	SetupTokenFileEnv = "ESHU_SETUP_TOKEN_FILE" // #nosec G101 -- environment variable name, not a credential
)

// LoadSetupTokenVerifier resolves ESHU_SETUP_TOKEN_FILE (taking precedence) or
// ESHU_SETUP_TOKEN through getenv and returns a constant-time verifier for
// SetupHandler.SetupTokenVerifier.
//
// Fail-closed rules:
//   - Neither env var set: returns (nil, nil) (generated-credential mode only).
//   - ESHU_SETUP_TOKEN_FILE set to an unreadable path, an empty/whitespace-
//     only file, or a token shorter than query.MinSetupTokenLength (32 bytes):
//     returns an actionable error without printing the token value.
//   - ESHU_SETUP_TOKEN set to whitespace-only or shorter than 32 bytes:
//     returns an actionable error without printing the token value.
func LoadSetupTokenVerifier(getenv func(string) string) (func(string) bool, error) {
	if getenv == nil {
		return nil, nil
	}
	if filePath := strings.TrimSpace(getenv(SetupTokenFileEnv)); filePath != "" {
		raw, err := os.ReadFile(filePath) // #nosec G304 -- path is operator-controlled via env, not request input
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", SetupTokenFileEnv, err)
		}
		token := strings.TrimSpace(string(raw))
		if token == "" {
			return nil, fmt.Errorf("%s is empty", SetupTokenFileEnv)
		}
		if len(token) < query.MinSetupTokenLength {
			return nil, fmt.Errorf("%s must be at least %d characters (got %d)", SetupTokenFileEnv, query.MinSetupTokenLength, len(token))
		}
		return query.NewSetupTokenVerifier(token), nil
	}
	if raw := getenv(SetupTokenEnv); raw != "" {
		token := strings.TrimSpace(raw)
		if token == "" {
			return nil, fmt.Errorf("%s is empty", SetupTokenEnv)
		}
		if len(token) < query.MinSetupTokenLength {
			return nil, fmt.Errorf("%s must be at least %d characters (got %d)", SetupTokenEnv, query.MinSetupTokenLength, len(token))
		}
		return query.NewSetupTokenVerifier(token), nil
	}
	return nil, nil
}
