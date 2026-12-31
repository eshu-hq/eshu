// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"strings"
	"testing"
)

func TestPayloadValuePagingSQLVariants(t *testing.T) {
	t.Parallel()

	for _, name := range []struct {
		label string
		sql   string
	}{
		{"first", ListFactsByKindAndPayloadValueQuery},
		{"cursor", ListFactsByKindAndPayloadValueCursorQuery},
		{"protected_first", ProtectedStaticFactsByPayloadQuery},
		{"protected_cursor", ProtectedStaticFactsByPayloadCursorQuery},
	} {
		if !strings.Contains(name.sql, FactEnvelopeSelectColumns) {
			t.Fatalf("%s query missing FactEnvelopeSelectColumns", name.label)
		}
		if !strings.Contains(name.sql, AllDomainFamiliesPredicateLiteral) {
			t.Fatalf("%s query missing AllDomainFamiliesPredicateLiteral", name.label)
		}
	}

	if !strings.Contains(ListFactsByKindAndPayloadValueCursorQuery, "(observed_at, fact_id) > ($6::timestamptz, $7::text)") {
		t.Fatal("cursor query missing keyset predicate")
	}
	if strings.Contains(ListFactsByKindAndPayloadValueQuery, "(observed_at, fact_id) >") {
		t.Fatal("first-page query must not embed cursor predicate")
	}
	if !strings.Contains(ProtectedStaticFactsByPayloadQuery, ProtectedStaticScopeFactPredicate) {
		t.Fatal("protected first-page query missing ProtectedStaticScopeFactPredicate")
	}
	if !strings.Contains(ProtectedStaticFactsByPayloadCursorQuery, ProtectedStaticScopeFactPredicate) {
		t.Fatal("protected cursor query missing ProtectedStaticScopeFactPredicate")
	}
}
