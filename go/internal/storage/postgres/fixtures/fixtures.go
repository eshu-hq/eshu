// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fixtures

import "database/sql"

// ConfigParserRow mirrors the parser's
// parsed_file_data.terraform_resources row shape from hclBasePayload in
// go/internal/parser/hcl/parser.go: the loader reconstructs the canonical
// address from resource_type + resource_name (the parser does not emit a
// single "address" key on the config side). Single shared copy for the
// postgres root and tfstate drift-evidence tests (issue #8552).
func ConfigParserRow(resourceType, resourceName string) string {
	return `{
		"name":"` + resourceType + `.` + resourceName + `",
		"resource_type":"` + resourceType + `",
		"resource_name":"` + resourceName + `",
		"path":"main.tf",
		"lang":"hcl",
		"line_number":1
	}`
}

// ConfigResourcesArray wraps one or more parser rows into the JSON
// array shape stored at parsed_file_data.terraform_resources.
func ConfigResourcesArray(rows ...string) []byte {
	out := "["
	for i, row := range rows {
		if i > 0 {
			out += ","
		}
		out += row
	}
	return []byte(out + "]")
}

// PadQueueFakeRow widens a staged queueFakeRows row to the column count a
// newer query scans, so older fixtures keep exercising the behavior they
// were written for. A row whose width has no padding rule is returned
// unchanged, and Scan then reports the count mismatch. Single shared copy
// for the postgres root and tfstate queue fakes (issue #8552).
func PadQueueFakeRow(row []any, columns int) []any {
	// Reducer claim rows gained a target-only claim epoch between attempt_count
	// and created_at. Older unrelated-domain fixtures intentionally omit it;
	// synthesize the zero opt-out value while target-domain fixtures exercise
	// the explicit ninth column.
	if columns == 9 && len(row) == 8 {
		row = append(row[:5:5], append([]any{int64(0)}, row[5:]...)...)
	}
	// Reducer claim rows now also return the persisted last_attempt_at token
	// between cycle_started_at and payload. Retention candidate rows gained an
	// 11th retention_class column (#11936) after the 10th bool delta_protected
	// column, so disambiguate 10->11 by checking row[9]'s type.
	if columns == 11 && len(row) == 10 {
		if _, isRetentionDeltaProtected := row[9].(bool); isRetentionDeltaProtected {
			return append(row[:10:10], "general")
		}
		row = append(row[:9:9], append([]any{row[8]}, row[9:]...)...)
	}
	// Reducer claim rows now also return the prior verdict's failure
	// evidence (class, message, details) between claimed_at and payload
	// (#11075). Older fixtures predate that output; zero-fill the triple so
	// they keep exercising the no-prior-failure behavior they were written
	// for. Dedicated failure-evidence tests stage explicit values and assert
	// them exactly. Ten-column fixtures first gain the last_attempt_at token
	// above, then the triple; both insertions land before the payload.
	if columns == 14 && len(row) == 10 {
		row = append(row[:9:9], append([]any{row[8], "", "", ""}, row[9:]...)...)
	}
	if columns == 14 && len(row) == 11 {
		row = append(row[:11:11], append([]any{"", "", ""}, row[11:]...)...)
	}
	// Reducer claim rows now also return replay_attempt_baseline between
	// attempt_count and the claim epoch (#11184) alongside the last requeue
	// reason between the failure evidence and the payload (#11615). Older
	// fixtures predate both outputs: pad them to the 15-column shape first
	// with the rules below, then zero-fill the baseline, so they keep
	// exercising the never-replayed behavior they were written for.
	// Dedicated baseline tests stage explicit values and assert them
	// exactly. An unknown width returns the row unchanged, and Scan then
	// reports the count mismatch.
	if columns == 16 {
		if len(row) == 16 {
			return row
		}
		padded := PadQueueFakeRow(row, 15)
		if len(padded) != 15 {
			return row
		}
		return append(padded[:5:5], append([]any{int64(0)}, padded[5:]...)...)
	}
	// Reducer claim rows now also return the last requeue reason between
	// the failure evidence and the payload (#11615). Older fixtures predate
	// that output; an invalid NullString keeps them exercising the
	// never-requeued behavior they were written for (it reads as
	// legacy_unclassified). Dedicated reason tests stage explicit values
	// and assert them exactly. The insertions mirror the 11- and 14-column
	// rules above, with the reason landing before the payload in every
	// shape.
	if columns == 15 && len(row) == 10 {
		row = append(row[:9:9], append([]any{row[8], "", "", "", sql.NullString{}}, row[9:]...)...)
	}
	if columns == 15 && len(row) == 11 {
		row = append(row[:11:11], append([]any{"", "", "", sql.NullString{}}, row[11:]...)...)
	}
	if columns == 15 && len(row) == 14 {
		row = append(row[:13:13], append([]any{sql.NullString{}}, row[13:]...)...)
	}
	// Retention candidate rows carry eleven columns: the #7981 identity triple,
	// the #7802 delta_protected flag, and the #11936 retention_class. Older
	// 6- and 9-column fixtures zero-fill the missing tail columns.
	if columns == 11 && len(row) == 6 {
		row = append(row[:6:6], "", false, "", false, "general")
	}
	if columns == 11 && len(row) == 9 {
		row = append(row[:9:9], false, "general")
	}
	if columns == 10 && len(row) == 6 {
		row = append(row[:6:6], "", false, "", false)
	}
	if columns == 10 && len(row) == 9 {
		row = append(row[:9:9], false)
	}
	// Drift commit queries now also return the file fact relative_path
	// after the payload array. Older 1-column []byte fixtures predate it;
	// zero-fill "" so they keep exercising the parser-path fallback.
	if columns == 2 && len(row) == 1 {
		if _, isBytes := row[0].([]byte); isBytes {
			return append(row[:1:1], "")
		}
	}
	// Fail UPDATEs now report the post-update outcome (matched, post_status,
	// post_flag) instead of the match count alone (#11159). Older fixtures
	// stage only the count; widen a single int64 count to the unflagged
	// dead-letter outcome the old statement produced, so they keep
	// exercising the behavior they were written for. Dedicated outcome
	// tests stage explicit triples and assert them exactly.
	if columns == 3 && len(row) == 1 {
		if matched, ok := row[0].(int64); ok {
			return []any{matched, "dead_letter", false}
		}
	}
	// Delta target rows (deltaUnionTargetQuery) carry six columns:
	// (is_delta, baseline, union_base, delta_incremental, status, active_gen_id).
	// Older 3-column fixtures omit the incremental/status/active-gen tail.
	if columns == 6 && len(row) == 3 {
		if _, isBool := row[0].(bool); isBool {
			return append(row[:3:3], false, "", "")
		}
	}
	// Delta overlay target rows (deltaOverlayTargetsQuery) carry six columns:
	// (scope_id, generation_id, baseline, union_base, candidates_json, delta_incremental).
	// Older 5-column fixtures omit delta_incremental.
	if columns == 6 && len(row) == 5 {
		if _, isStr := row[0].(string); isStr {
			if _, isStr4 := row[4].(string); isStr4 {
				return append(row[:5:5], false)
			}
		}
	}
	// Delta union active generation rows carry five columns:
	// (scope_id, generation_id, is_delta, baseline, delta_incremental).
	// Older 4-column fixtures omit delta_incremental.
	if columns == 5 && len(row) == 4 {
		if _, isBool := row[2].(bool); isBool {
			return append(row[:4:4], false)
		}
	}
	return row
}
