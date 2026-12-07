// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import "slices"

// Exported test helpers for external dns_test package live EXPLAIN proofs.
var AWSRelevantResourceTypesForTest = slices.Clone(awsDNSJoinResourceTypes)

const LoadActiveAWSAccountResourcesSQLForTest = loadActiveAWSAccountResourcesSQL

func BuildReadDNSRecordsSQLForTest(filter Filter, cursor *Cursor) (string, []any, error) {
	norm, c, err := normalizeFilter(filter)
	if err != nil {
		return "", nil, err
	}
	if cursor != nil {
		c = cursor
	}
	query, args := buildReadDNSRecordsSQL(norm, c)
	return query, args, nil
}
