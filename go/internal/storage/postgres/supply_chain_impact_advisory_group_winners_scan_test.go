// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func advisoryGroupWinnerFakeRow(subjectDigest string, workloadsJSON []byte) []any {
	return []any{
		"repository:r1", "pkg:npm/a", "npm", "pkg:npm/a@1.0.0", "CVE-2026-0001", "GHSA-aaaa-bbbb-cccc",
		[]byte(`["GHSA-aaaa-bbbb-cccc"]`), subjectDigest, workloadsJSON,
	}
}

// TestQualifyingAdvisoryGroupWinnersScansImpactColumns proves the #12258
// impact columns decode: workload_ids JSON becomes WorkloadIDs in stored
// order, an absent (NULL) column leaves them nil, and malformed JSON fails
// the read with the decode cause wrapped.
func TestQualifyingAdvisoryGroupWinnersScansImpactColumns(t *testing.T) {
	t.Parallel()

	digest := "sha256:aa"
	queryer := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{
		advisoryGroupWinnerFakeRow(digest, []byte(`["workload:b","workload:a"]`)),
		advisoryGroupWinnerFakeRow("", nil),
	}}}}
	winners, err := NewFactStore(queryer).QualifyingAdvisoryGroupWinners(context.Background(), "CVE-2026-0001")
	if err != nil {
		t.Fatalf("QualifyingAdvisoryGroupWinners: %v", err)
	}
	if len(winners) != 2 {
		t.Fatalf("winners = %+v", winners)
	}
	if winners[0].SubjectDigest != digest || !reflect.DeepEqual(winners[0].WorkloadIDs, []string{"workload:b", "workload:a"}) {
		t.Fatalf("winner 0 = %+v", winners[0])
	}
	if winners[1].WorkloadIDs != nil || winners[1].SubjectDigest != "" {
		t.Fatalf("a NULL workload_ids column must leave WorkloadIDs nil: %+v", winners[1])
	}

	bad := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{advisoryGroupWinnerFakeRow("", []byte(`{"not":"a list"`))}}}}
	_, err = NewFactStore(bad).QualifyingAdvisoryGroupWinners(context.Background(), "CVE-2026-0001")
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("malformed workload_ids error = %v, want the JSON syntax error wrapped", err)
	}
}
