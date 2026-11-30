// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"database/sql/driver"
	"fmt"
	"time"
)

// Incident runtime wiring fixture (#11848). Root query's core-router test and
// cmd/eshu-local-api's handler-wiring test both build the incident handler
// through its production constructor over one *sql.DB and drive an incident
// whose PagerDuty service URL matches catalog operational links. The answers
// below route the incident store's direct reads plus its injected catalog,
// container image and CI/CD sub-store reads. Every other read (timeline,
// changes, routing, Kubernetes, review) gets the routed driver's empty answer.

// Route keys and identities the incident runtime fixture answers.
const (
	// IncidentRuntimeProviderIncidentID is the PagerDuty incident id served.
	IncidentRuntimeProviderIncidentID = "PRUN123"
	// IncidentRuntimeServiceURL is the incident's PagerDuty service URL, the
	// key the operational-link read binds.
	IncidentRuntimeServiceURL = "https://example.pagerduty.com/services/PSVC1"
	// IncidentRuntimeRepositoryID is the catalog-correlated repository.
	IncidentRuntimeRepositoryID = "repo-checkout"
	// IncidentRuntimeDigest is the image digest the image and CI/CD rows share.
	IncidentRuntimeDigest = "sha256:runtime"
	// IncidentRuntimeCommitSHA is the commit the CI/CD run built.
	IncidentRuntimeCommitSHA = "abc123def456"

	// IncidentCatalogCorrelationFactKind is the first bind value of the
	// service-catalog correlation read.
	IncidentCatalogCorrelationFactKind = "reducer_service_catalog_correlation"
	// IncidentCICDRunCorrelationFactKind is the first bind value of the CI/CD
	// run correlation read.
	IncidentCICDRunCorrelationFactKind = "reducer_ci_cd_run_correlation"
	// IncidentContainerImageQueryFragment identifies the container image
	// identity read by its source relation.
	IncidentContainerImageQueryFragment = "container_image_identity_current_supports"
	// IncidentOperationalLinkQueryFragment identifies the operational-link read.
	IncidentOperationalLinkQueryFragment = "fact.fact_kind = 'service_catalog.operational_link'"
	// IncidentPullRequestQueryFragment identifies the review stage's
	// pull-request-by-commit read.
	IncidentPullRequestQueryFragment = "event_kind = 'pull_request_merged'"
)

// IncidentRuntimeFailures fails one injected sub-store read when set.
type IncidentRuntimeFailures struct {
	// Catalog fails the service-catalog correlation read.
	Catalog error
	// Images fails the container image identity read.
	Images error
	// CICD fails the CI/CD run correlation read.
	CICD error
}

// IncidentRuntimeAnswers returns routed answers for one active PagerDuty
// incident whose service URL matches links operational-link rows, plus one
// exact catalog correlation, one exact image identity, and one exact CI/CD
// run for that image. failures replaces a sub-store answer with its error.
func IncidentRuntimeAnswers(links int, failures IncidentRuntimeFailures) []RoutedQueryAnswer {
	observedAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	factColumns := []string{
		"fact_id", "scope_id", "generation_id", "source_confidence", "source_uri",
		"source_record_id", "observed_at", "schema_version", "payload",
	}
	anchorPayload := fmt.Sprintf(
		`{"provider":"pagerduty","status":"triggered","title":"checkout-api elevated errors",`+
			`"service":{"id":"PSVC1","summary":"checkout-api","url":%q}}`,
		IncidentRuntimeServiceURL,
	)
	linkRows := make([][]driver.Value, 0, links)
	for i := range links {
		linkRows = append(linkRows, []driver.Value{
			fmt.Sprintf("op-link-%d", i), "catalog:backstage", "generation-link", "reported",
			"backstage://catalog", fmt.Sprintf("op-link-%d", i), observedAt, "1.0.0",
			[]byte(fmt.Sprintf(
				`{"provider":"backstage","entity_ref":"component:default/checkout-api-%d","link_type":"pagerduty","title":"PagerDuty","url":%q}`,
				i, IncidentRuntimeServiceURL,
			)),
		})
	}
	return []RoutedQueryAnswer{
		{
			QueryContains: "fact.fact_kind = 'incident.record'",
			Columns:       factColumns,
			Rows: [][]driver.Value{{
				"incident-fact", "pagerduty:account:prod", "generation-1", "reported",
				"https://example.pagerduty.com/incidents/" + IncidentRuntimeProviderIncidentID,
				IncidentRuntimeProviderIncidentID, observedAt, "1.0.0", []byte(anchorPayload),
			}},
		},
		{
			QueryContains: IncidentOperationalLinkQueryFragment,
			Columns:       factColumns,
			Rows:          linkRows,
		},
		{
			FirstArg: IncidentCatalogCorrelationFactKind,
			Columns:  []string{"fact_id", "payload"},
			Rows: [][]driver.Value{{
				"catalog-correlation",
				[]byte(fmt.Sprintf(
					`{"provider":"backstage","entity_ref":"component:default/checkout-api-0","display_name":"Checkout API",`+
						`"repository_id":%q,"service_id":"service:checkout-api","outcome":"exact","reason":"catalog repository id matches"}`,
					IncidentRuntimeRepositoryID,
				)),
			}},
			Err: failures.Catalog,
		},
		{
			QueryContains: IncidentContainerImageQueryFragment,
			Columns:       []string{"fact_id", "source_confidence", "payload"},
			Rows: [][]driver.Value{{
				"image-identity", "derived",
				[]byte(fmt.Sprintf(
					`{"digest":%q,"image_ref":"registry.example/checkout@%s","repository_id":%q,"outcome":"exact","identity_strength":"digest"}`,
					IncidentRuntimeDigest, IncidentRuntimeDigest, IncidentRuntimeRepositoryID,
				)),
			}},
			Err: failures.Images,
		},
		{
			FirstArg: IncidentCICDRunCorrelationFactKind,
			Columns:  []string{"fact_id", "payload"},
			Rows: [][]driver.Value{{
				"cicd-run",
				[]byte(fmt.Sprintf(
					`{"provider":"github","run_id":"42","repository_id":%q,"commit_sha":%q,"artifact_digest":%q,"outcome":"exact"}`,
					IncidentRuntimeRepositoryID, IncidentRuntimeCommitSHA, IncidentRuntimeDigest,
				)),
			}},
			Err: failures.CICD,
		},
	}
}
