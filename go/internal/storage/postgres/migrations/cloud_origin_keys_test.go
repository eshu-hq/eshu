// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestCloudOriginKeySQLShapes pins the shared #12444 key expressions: the
// materializer and the legacy query builders must emit these exact bytes so
// a match_key written from fact_records joins the owner raw identity the
// legacy lateral/CTE paths compute.
func TestCloudOriginKeySQLShapes(t *testing.T) {
	t.Parallel()

	scan := CloudTFStateScanKeySQL("st")
	for _, want := range []string{
		"st.payload->'attributes'->>'arn'",
		"st.payload->'attributes'->>'self_link'",
		"st.payload->'attributes'->>'id'",
		"LIKE '/subscriptions/%' THEN lower(",
		"'//\\1.googleapis.com/\\2'",
	} {
		if !strings.Contains(scan, want) {
			t.Fatalf("scan key SQL missing %q:\n%s", want, scan)
		}
	}
	if got := CloudTFStateConfigRepoSQL("f."); got != "COALESCE(NULLIF(BTRIM(f.payload->>'config_repo_id'), ''), NULLIF(BTRIM(f.payload->>'repo_id'), ''), '')" {
		t.Fatalf("config repo SQL = %q", got)
	}
	if !strings.Contains(CloudTFStateMultiCloudPredicateSQL("f"), "LIKE '//%'") {
		t.Fatal("multi-cloud predicate lost GCP arm")
	}
	if !strings.Contains(CloudTFStateIdentitySQL("f"), "regexp_replace(") {
		t.Fatal("identity SQL lost GCP normalization")
	}
}
