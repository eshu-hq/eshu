// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	control "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
)

// TestWorkflowControlBootstrapDefinitionRegistered proves the workflow
// control plane tables stay present in the v1.0 baseline after the store
// moved to workflow/control.
func TestWorkflowControlBootstrapDefinitionRegistered(t *testing.T) {
	t.Parallel()

	definitions := postgres.BootstrapDefinitions()
	for _, definition := range definitions {
		if definition.Path != migrations.BaselinePath {
			continue
		}
		if !utf8.ValidString(definition.SQL) {
			t.Fatal("baseline definition SQL is not valid UTF-8")
		}
		for _, want := range []string{
			"CREATE TABLE IF NOT EXISTS workflow_runs",
			"CREATE TABLE IF NOT EXISTS workflow_work_items",
			"CREATE TABLE IF NOT EXISTS workflow_claims",
		} {
			if !containsSQLForTest(definition.SQL, want) {
				t.Fatalf("baseline definition SQL missing %q", want)
			}
		}
		for _, banned := range []string{"storage/postgres/workflow_control", "goose", "migrate"} {
			if strings.Contains(definition.SQL, banned) {
				t.Fatalf("baseline definition SQL contains banned surface %q", banned)
			}
		}

		return
	}

	t.Fatalf("%s definition is not registered", migrations.BaselinePath)
}

// TestWorkflowCoordinatorStateBootstrapDefinitionRegistered proves the
// coordinator state table stays present in the v1.0 baseline after the move.
func TestWorkflowCoordinatorStateBootstrapDefinitionRegistered(t *testing.T) {
	t.Parallel()

	definitions := postgres.BootstrapDefinitions()
	for _, definition := range definitions {
		if definition.Path != migrations.BaselinePath {
			continue
		}
		if !containsSQLForTest(definition.SQL, "CREATE TABLE IF NOT EXISTS collector_instances") {
			t.Fatal("baseline definition SQL missing collector_instances")
		}
		return
	}

	t.Fatalf("%s definition is not registered", migrations.BaselinePath)
}

func stripLeadingSQLComments(raw string) string {
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if len(lines) == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "--")) {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// TestCollectorInstanceProjectionMigrationMatchesSchemaMirror guards that
// migration 367 matches pgshared.CollectorInstanceProjectionSchemaSQL and is
// carried by control.WorkflowCoordinatorStateSchemaSQL.
func TestCollectorInstanceProjectionMigrationMatchesSchemaMirror(t *testing.T) {
	t.Parallel()

	migration := collectorInstanceProjectionMigration(t)
	if got, want := stripLeadingSQLComments(migration.SQL), strings.TrimSpace(pgshared.CollectorInstanceProjectionSchemaSQL); got != want {
		t.Fatalf("migration 367 body and CollectorInstanceProjectionSchemaSQL differ:\nmigration:\n%s\nconstant:\n%s", got, want)
	}
	if !strings.Contains(control.WorkflowCoordinatorStateSchemaSQL(), strings.TrimSpace(pgshared.CollectorInstanceProjectionSchemaSQL)) {
		t.Fatal("WorkflowCoordinatorStateSchemaSQL does not carry the projection DDL, so EnsureSchema tables would miss the columns")
	}
}

// TestCollectorInstanceProjectionVersionMatchesMigrationLiteral guards that
// pgshared.CollectorInstanceProjectionVersion matches migration 367's literal.
func TestCollectorInstanceProjectionVersionMatchesMigrationLiteral(t *testing.T) {
	t.Parallel()

	match := regexp.MustCompile(`projection_version IS NOT DISTINCT FROM (\d+)`).FindStringSubmatch(collectorInstanceProjectionMigration(t).SQL)
	if match == nil {
		t.Fatal("migration 367 does not pin a projection_version literal in projection_current")
	}
	literal, err := strconv.Atoi(match[1])
	if err != nil {
		t.Fatalf("parse version literal %q: %v", match[1], err)
	}
	if literal != pgshared.CollectorInstanceProjectionVersion {
		t.Fatalf("migration projection_version literal = %d, CollectorInstanceProjectionVersion = %d; bump both together", literal, pgshared.CollectorInstanceProjectionVersion)
	}
}

// collectorInstanceProjectionMigration returns the synthetic migration 367
// definition carrying the pgshared projection DDL.
func collectorInstanceProjectionMigration(t *testing.T) postgres.Definition {
	t.Helper()
	return postgres.Definition{
		Name: "collector_instances_projection",
		Path: "test/367_collector_instances_projection.sql",
		SQL:  pgshared.CollectorInstanceProjectionSchemaSQL,
	}
}

// containsSQLForTest reports whether s contains substr after whitespace and
// case normalization.
func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}
