// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestFactDomainFamilyCanonicalCloudIncidentMigrationParity pins migration 034
// as a metadata-only CREATE OR REPLACE FUNCTION covering every fact kind in
// facts.AllFactKindDomainFamilies() so Postgres fact_records CHECK constraints
// stay in exact parity with Go partition routing.
func TestFactDomainFamilyCanonicalCloudIncidentMigrationParity(t *testing.T) {
	t.Parallel()

	sql := definitionSQLBySuffix(t, "034_fact_domain_family_canonical_cloud_incident.sql")
	if !containsSQLForTest(sql, "CREATE OR REPLACE FUNCTION fact_domain_family(kind text) RETURNS text") {
		t.Fatal("034 must replace fact_domain_family(kind text)")
	}
	for kind := range facts.AllFactKindDomainFamilies() {
		quoted := fmt.Sprintf("'%s'", kind)
		if !strings.Contains(sql, quoted) {
			t.Errorf("034 fact_domain_family missing mapped kind %s", quoted)
		}
	}
}
