// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"errors"
	"strings"
	"time"
)

func normalizeBootstrapRecord(record LocalIdentityBootstrapRecord) LocalIdentityBootstrapRecord {
	record.TenantID = strings.TrimSpace(record.TenantID)
	record.WorkspaceID = strings.TrimSpace(record.WorkspaceID)
	record.UserID = strings.TrimSpace(record.UserID)
	record.SubjectIDHash = strings.TrimSpace(record.SubjectIDHash)
	record.ProfileHandleHash = strings.TrimSpace(record.ProfileHandleHash)
	record.PasswordHash = strings.TrimSpace(record.PasswordHash)
	record.PasswordAlgorithm = strings.TrimSpace(record.PasswordAlgorithm)
	record.PasswordParametersHash = strings.TrimSpace(record.PasswordParametersHash)
	record.MFAFactorID = strings.TrimSpace(record.MFAFactorID)
	record.MFAFactorKind = strings.TrimSpace(record.MFAFactorKind)
	record.MFACredentialHandle = strings.TrimSpace(record.MFACredentialHandle)
	record.PolicyRevisionHash = strings.TrimSpace(record.PolicyRevisionHash)
	record.RecoveryCodeHashes = cleanLocalIdentityHashes(record.RecoveryCodeHashes)
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now().UTC()
	} else {
		record.CreatedAt = record.CreatedAt.UTC()
	}
	return record
}

func validateBootstrapRecord(record LocalIdentityBootstrapRecord) error {
	if record.TenantID == "" || record.WorkspaceID == "" || record.UserID == "" ||
		record.SubjectIDHash == "" || record.PasswordHash == "" ||
		record.PasswordAlgorithm == "" || record.PasswordParametersHash == "" ||
		record.PolicyRevisionHash == "" {
		return errors.New("local identity bootstrap record is incomplete")
	}
	if record.MFAFactorID == "" || record.MFAFactorKind == "" || len(record.RecoveryCodeHashes) == 0 {
		return ErrLocalIdentityAdminMFARequired
	}
	return nil
}

func cleanLocalIdentityHashes(values []string) []string {
	cleaned := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		cleaned = append(cleaned, value)
	}
	return cleaned
}
