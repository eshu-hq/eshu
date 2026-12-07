// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"reflect"
	"slices"
	"testing"
)

// TestSchemaIndexesIncludeCloudAndDNSLookupIndexes pins the additive secondary
// indexes for #12222 so deployed-infrastructure repository trace and DNS
// reverse-lookup queries execute as indexed seeks rather than label scans.
func TestSchemaIndexesIncludeCloudAndDNSLookupIndexes(t *testing.T) {
	t.Parallel()

	wants := []struct {
		stmt  string
		label string
		props []string
	}{
		{
			stmt:  "CREATE INDEX cloud_resource_owning_repo_id IF NOT EXISTS FOR (r:CloudResource) ON (r.owning_repo_id)",
			label: "CloudResource",
			props: []string{"owning_repo_id"},
		},
		{
			stmt:  "CREATE INDEX dns_record_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.id)",
			label: "DNSRecord",
			props: []string{"id"},
		},
		{
			stmt:  "CREATE INDEX dns_record_owning_repo_id IF NOT EXISTS FOR (d:DNSRecord) ON (d.owning_repo_id)",
			label: "DNSRecord",
			props: []string{"owning_repo_id"},
		},
		{
			stmt:  "CREATE INDEX dns_record_normalized_record_name IF NOT EXISTS FOR (d:DNSRecord) ON (d.normalized_record_name)",
			label: "DNSRecord",
			props: []string{"normalized_record_name"},
		},
		{
			stmt:  "CREATE INDEX dns_record_record_name IF NOT EXISTS FOR (d:DNSRecord) ON (d.record_name)",
			label: "DNSRecord",
			props: []string{"record_name"},
		},
	}

	allStmts := SchemaStatements()
	byLabel := SchemaIndexKeysByLabel()
	for _, want := range wants {
		if !slices.Contains(allStmts, want.stmt) {
			t.Errorf("SchemaStatements() missing %q", want.stmt)
		}
		for _, backend := range []SchemaBackend{SchemaBackendNeo4j, SchemaBackendNornicDB} {
			stmts, err := SchemaStatementsForBackend(backend)
			if err != nil {
				t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", backend, err)
			}
			if !slices.Contains(stmts, want.stmt) {
				t.Errorf("SchemaStatementsForBackend(%q) missing %q", backend, want.stmt)
			}
		}
		found := false
		for _, props := range byLabel[want.label] {
			if reflect.DeepEqual(props, want.props) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("SchemaIndexKeysByLabel()[%q] = %v, want %v entry", want.label, byLabel[want.label], want.props)
		}
	}
}
