// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"fmt"
	"strings"
)

const delegatedAdminAccountsEnv = "ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS"

// loadDelegatedAdminAccounts parses the comma-separated allowlist of canonical
// 12-digit non-zero AWS account IDs authorized for delegated-admin
// cloud_security_finding admission (#13074). Unset or blank input returns a nil
// allowlist (default-deny); any empty or non-canonical segment fails startup.
func loadDelegatedAdminAccounts(getenv func(string) string) (map[string]struct{}, error) {
	if getenv == nil {
		return nil, nil
	}
	raw := strings.TrimSpace(getenv(delegatedAdminAccountsEnv))
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	accounts := make(map[string]struct{}, len(parts))
	for _, seg := range parts {
		acct := strings.TrimSpace(seg)
		if !isCanonicalAWSAccountID(acct) {
			return nil, fmt.Errorf(
				"invalid %s segment %q: must be a canonical 12-digit non-zero AWS account ID",
				delegatedAdminAccountsEnv,
				seg,
			)
		}
		accounts[acct] = struct{}{}
	}
	return accounts, nil
}

func isCanonicalAWSAccountID(s string) bool {
	if len(s) != 12 {
		return false
	}
	allZero := true
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		if s[i] != '0' {
			allZero = false
		}
	}
	return !allZero
}
