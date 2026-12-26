// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import "testing"

// TestBuildVariableRowDatasourceIDPrefersFirstNonBlank pins the Wave 2
// migration of buildVariableRow to textutil.FirstNonEmpty: the datasource row
// name uses the first non-blank of datasource name, JNDI name, host, then the
// "default" fallback, with surrounding whitespace trimmed.
func TestBuildVariableRowDatasourceIDPrefersFirstNonBlank(t *testing.T) {
	t.Parallel()

	base := &variableRecord{
		line:         7,
		configKind:   ConfigKindDatasource,
		sourceFormat: "properties",
	}

	jndi := *base
	jndi.datasourceName = "   "
	jndi.jndiName = "  jdbc/app  "
	jndi.host = "db.example"
	row := buildVariableRow(&jndi, 7)
	if got := row["name"]; got != ConfigKindDatasource+":jdbc/app" {
		t.Fatalf("name = %q, want the JNDI fallback", got)
	}

	explicit := *base
	explicit.datasourceName = "  primary  "
	explicit.jndiName = "jdbc/app"
	explicit.host = "db.example"
	row = buildVariableRow(&explicit, 7)
	if got := row["name"]; got != ConfigKindDatasource+":primary" {
		t.Fatalf("name = %q, want the trimmed datasource name to win", got)
	}

	blank := *base
	row = buildVariableRow(&blank, 7)
	if got := row["name"]; got != ConfigKindDatasource+":default" {
		t.Fatalf("name = %q, want the default fallback", got)
	}
}
