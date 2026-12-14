// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

// setupClaimRequest carries either the generated one-time bootstrap credential
// (username + password) or the orchestrator-agnostic ESHU_SETUP_TOKEN[_FILE]
// value (setup_token) the operator is claiming the instance with (step 1).
type setupClaimRequest struct {
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	SetupToken string `json:"setup_token,omitempty"`
}

// setupAdminRequest reproves the bootstrap credential or setup_token, supplies
// the new administrator password, and optionally renames the super-user login
// username via new_username (defaults to keeping the existing username when
// omitted, issue #12776).
type setupAdminRequest struct {
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	SetupToken  string `json:"setup_token,omitempty"`
	NewUsername string `json:"new_username,omitempty"`
	NewPassword string `json:"new_password"`
}

// setupMFARequest reproves the bootstrap credential or setup_token to
// authorize the MFA-enrollment step (step 3). When defer_seal is false
// (default), step 3 permanently seals setup_completed_at; when defer_seal is
// true, step 3 issues the authenticated owner session and defers the permanent
// seal to step 4 (POST /api/v0/auth/setup/complete, issue #12776).
type setupMFARequest struct {
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	SetupToken string `json:"setup_token,omitempty"`
	DeferSeal  bool   `json:"defer_seal,omitempty"`
}

// setupCompleteRequest is the strict empty-object body for step 4
// (POST /api/v0/auth/setup/complete).
type setupCompleteRequest struct{}
