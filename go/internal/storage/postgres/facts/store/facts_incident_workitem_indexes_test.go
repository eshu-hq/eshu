// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"strings"
	"testing"
)

func TestFactRecordSchemaIncludesIncidentWorkItemIndexes(t *testing.T) {
	t.Parallel()

	const retired = "fact_records_work_item_external_link_url_idx"
	if strings.Contains(factRecordSchemaSourceForTest, retired) {
		t.Fatalf("factRecordSchemaSourceForTest must not recreate retired index %s (#11937 Part 1B)", retired)
	}
	for _, want := range []string{
		"fact_records_work_item_record_key_idx",
		"fact_kind = 'work_item.record'",
		"(payload->>'work_item_key')",
	} {
		if !strings.Contains(factRecordSchemaSourceForTest, want) {
			t.Fatalf("factRecordSchemaSourceForTest missing %q", want)
		}
	}
}
