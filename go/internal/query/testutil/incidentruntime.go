// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"database/sql/driver"
	"fmt"
	"time"
)

// Incident runtime wiring fixture (#11848). Root query's core-router tests and
// cmd/eshu-local-api's handler-wiring test both build the incident handler
// through its production constructor over one *sql.DB and drive an incident
// whose PagerDuty service URL matches catalog operational links. The answers
// below route the incident store's direct reads plus its injected catalog,
// container image and CI/CD sub-store reads, the review stage's pull-request
// and work-item reads, and the declared, applied and observed PagerDuty
// routing reads (the applied row lives in an ungranted Terraform state scope;
// one observed row comes from another PagerDuty account scope and one from
// the incident's own), and the related-change read for the incident's own
// service and for another service in its account scope. Every other read
// (timeline, coverage warnings, work-item metadata) gets the routed driver's
// empty answer.
//
// The catalog, image, CI/CD, and declared/observed routing answers honor the
// repository-grant arrays and scope parameters their stores bind, the way the
// stores' SQL predicates do: a scoped read whose grant or anchor scope does not
// admit a row sees no rows for it before LIMIT. The Kubernetes answer has no
// grant argument in this fixture; its rows carry a cluster scope id that the
// incident store must check itself.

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
	// IncidentRuntimeClusterScopeID is the scope of the Kubernetes
	// correlation fact.
	IncidentRuntimeClusterScopeID = "kubernetes:cluster:prod"
	// IncidentRuntimeWorkloadName is the Kubernetes workload running the image.
	IncidentRuntimeWorkloadName = "checkout-api-workload"
	// IncidentReviewPullRequestRepository is the GitHub repository of the
	// merged pull request that names the built commit; no grant names it.
	IncidentReviewPullRequestRepository = "secret-org/ungranted-repo"
	// IncidentReviewWorkItemSummary is the Jira summary of the work item the
	// pull request title names.
	IncidentReviewWorkItemSummary = "TOPSECRET work item summary"
	// IncidentDeclaredRoutingRepositoryID is the repository holding the
	// Terraform PagerDuty declaration for the incident service.
	IncidentDeclaredRoutingRepositoryID = "repo-pagerduty-config"
	// IncidentDeclaredRoutingPath is that declaration's file path.
	IncidentDeclaredRoutingPath = "infra/pagerduty-secret.tf"
	// IncidentAnchorScopeID is the PagerDuty account scope of the incident.
	IncidentAnchorScopeID = "pagerduty:account:prod"
	// IncidentAppliedRoutingScopeID is the Terraform state scope of the applied
	// PagerDuty resource; no grant names it.
	IncidentAppliedRoutingScopeID = "terraform:state:secret-team"
	// IncidentAppliedRoutingStateAddress is that resource's state address.
	IncidentAppliedRoutingStateAddress = "module.secret_team.pagerduty_service.LEAKED_STATE_ADDR"
	// IncidentObservedForeignScopeID is another PagerDuty account scope that
	// observes a service with the same id.
	IncidentObservedForeignScopeID = "pagerduty:account:leaked"
	// IncidentObservedForeignSourceURL is that observation's source URL.
	IncidentObservedForeignSourceURL = "https://LEAKED-TENANT.pagerduty.com/services/PSVC1"
	// IncidentObservedOwnSourceURL is the observation from the incident's own
	// PagerDuty account scope.
	IncidentObservedOwnSourceURL = "https://example.pagerduty.com/services/PSVC1/observed"
	// IncidentServiceID is the incident's own PagerDuty service id.
	IncidentServiceID = "PSVC1"
	// IncidentOtherServiceID is another PagerDuty service in the same account
	// scope, owned by a repository no test grant names.
	IncidentOtherServiceID = "PSVC_OTHER"
	// IncidentOwnChangeURL is the source URL of the change on the incident's
	// own service.
	IncidentOwnChangeURL = "https://github.com/eshu/checkout/commit/own123"
	// IncidentForeignChangeID is the change id on the other service.
	IncidentForeignChangeID = "OTHER-TEAM-SECRET-CHANGE"
	// IncidentForeignChangeURL is that change's source URL.
	IncidentForeignChangeURL = "https://github.com/secret-org/payroll/commit/deadbeef"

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
	// IncidentKubernetesQueryFragment identifies the Kubernetes correlation read.
	IncidentKubernetesQueryFragment = "fact.fact_kind = 'reducer_kubernetes_correlation'"
	// IncidentPullRequestQueryFragment identifies the review stage's
	// pull-request-by-commit read.
	IncidentPullRequestQueryFragment = "event_kind = 'pull_request_merged'"
	// IncidentWorkItemQueryFragment identifies the review stage's work-item
	// record read.
	IncidentWorkItemQueryFragment = "fact.fact_kind = 'work_item.record'"
	// IncidentDeclaredRoutingQueryFragment identifies the declared PagerDuty
	// routing read.
	IncidentDeclaredRoutingQueryFragment = "entity_type = 'PagerDutyDeclaration'"
	// IncidentChangeQueryFragment identifies the related-change read.
	IncidentChangeQueryFragment = "fact.fact_kind = 'change.record'"
	// IncidentAppliedRoutingQueryFragment identifies the applied PagerDuty
	// routing read.
	IncidentAppliedRoutingQueryFragment = "fact.fact_kind = 'incident_routing.applied_pagerduty_resource'"
	// IncidentObservedRoutingQueryFragment identifies the observed PagerDuty
	// routing read.
	IncidentObservedRoutingQueryFragment = "fact.fact_kind = 'incident_routing.observed_pagerduty_service'"

	// IncidentCorrelationGrantArgIndex is the zero-based bind index of the
	// AllowedRepositoryIDs array on the catalog and CI/CD reads ($13).
	IncidentCorrelationGrantArgIndex = 12
	// IncidentCorrelationScopeGrantArgIndex is the zero-based bind index of
	// the AllowedScopeIDs array on the catalog and CI/CD reads ($14).
	IncidentCorrelationScopeGrantArgIndex = 13
	// IncidentImageGrantArgIndex is the zero-based bind index of the
	// AllowedSourceRepositoryIDs array on the image read ($8).
	IncidentImageGrantArgIndex = 7
	// IncidentDeclaredRoutingGrantArgIndex is the zero-based bind index of the
	// AllowedRepositoryIDs array on the declared routing read ($3).
	IncidentDeclaredRoutingGrantArgIndex = 2
	// IncidentDeclaredRoutingScopeGrantArgIndex is the zero-based bind index of
	// the AllowedScopeIDs array on the declared routing read ($4).
	IncidentDeclaredRoutingScopeGrantArgIndex = 3
	// IncidentObservedRoutingScopeArgIndex is the zero-based bind index of the
	// scoped anchor scope id on the observed routing read ($4).
	IncidentObservedRoutingScopeArgIndex = 3
)

// IncidentRuntimeOptions varies the incident runtime fixture.
type IncidentRuntimeOptions struct {
	// CatalogErr fails the service-catalog correlation read.
	CatalogErr error
	// ImagesErr fails the container image identity read.
	ImagesErr error
	// CICDErr fails the CI/CD run correlation read.
	CICDErr error
	// ImageSourceRepositoryID overrides the image row's source repository
	// (default IncidentRuntimeRepositoryID).
	ImageSourceRepositoryID string
	// CICDRepositoryID overrides the CI/CD row's repository (default
	// IncidentRuntimeRepositoryID).
	CICDRepositoryID string
}

// IncidentRuntimeAnswers returns routed answers for one active PagerDuty
// incident whose service URL matches links operational-link rows, plus one
// exact catalog correlation, one exact image identity, one exact CI/CD run
// and one exact Kubernetes correlation for that image.
func IncidentRuntimeAnswers(links int, opts IncidentRuntimeOptions) []RoutedQueryAnswer {
	imageSource := firstNonEmptyFixture(opts.ImageSourceRepositoryID, IncidentRuntimeRepositoryID)
	cicdRepository := firstNonEmptyFixture(opts.CICDRepositoryID, IncidentRuntimeRepositoryID)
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
	return append([]RoutedQueryAnswer{
		{
			QueryContains: "fact.fact_kind = 'incident.record'",
			Columns:       factColumns,
			Rows: [][]driver.Value{{
				"incident-fact", IncidentAnchorScopeID, "generation-1", "reported",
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
			Err:   opts.CatalogErr,
			Admit: correlationGrantAdmits(IncidentRuntimeRepositoryID),
		},
		{
			QueryContains: IncidentContainerImageQueryFragment,
			Columns:       []string{"fact_id", "source_confidence", "payload"},
			Rows: [][]driver.Value{{
				"image-identity", "derived",
				[]byte(fmt.Sprintf(
					`{"digest":%q,"image_ref":"registry.example/checkout@%s","repository_id":%q,`+
						`"source_repository_ids":[%q],"outcome":"exact","identity_strength":"digest"}`,
					IncidentRuntimeDigest, IncidentRuntimeDigest, IncidentRuntimeRepositoryID, imageSource,
				)),
			}},
			Err: opts.ImagesErr,
			Admit: func(args []driver.Value) bool {
				return arrayAdmits(args, IncidentImageGrantArgIndex, imageSource)
			},
		},
		{
			FirstArg: IncidentCICDRunCorrelationFactKind,
			Columns:  []string{"fact_id", "payload"},
			Rows: [][]driver.Value{{
				"cicd-run",
				[]byte(fmt.Sprintf(
					`{"provider":"github","run_id":"42","repository_id":%q,"commit_sha":%q,"artifact_digest":%q,"outcome":"exact"}`,
					cicdRepository, IncidentRuntimeCommitSHA, IncidentRuntimeDigest,
				)),
			}},
			Err:   opts.CICDErr,
			Admit: correlationGrantAdmits(cicdRepository),
		},
		{
			QueryContains: IncidentPullRequestQueryFragment,
			Admit:         reviewGrantAdmitsUnscopedOnly,
			Columns: []string{
				"trigger_id", "provider", "repository_full_name", "target_sha",
				"pull_request_number", "pull_request_url", "pull_request_title",
			},
			Rows: [][]driver.Value{{
				"trigger-1", "github", IncidentReviewPullRequestRepository, IncidentRuntimeCommitSHA,
				"42", "https://github.com/" + IncidentReviewPullRequestRepository + "/pull/42", "Fix OPS-123",
			}},
		},
		{
			QueryContains: IncidentWorkItemQueryFragment,
			Admit:         reviewGrantAdmitsUnscopedOnly,
			Columns:       factColumns,
			Rows: [][]driver.Value{{
				"work-item-fact", "jira:cloud:secret", "generation-wi", "reported",
				"jira://OPS-123", "OPS-123", observedAt, "1.0.0",
				[]byte(fmt.Sprintf(
					`{"provider":"jira_cloud","provider_work_item_id":"10001","work_item_key":"OPS-123","summary":%q}`,
					IncidentReviewWorkItemSummary,
				)),
			}},
		},
		{
			QueryContains: IncidentKubernetesQueryFragment,
			Columns:       factColumns,
			Rows: [][]driver.Value{{
				"k8s-correlation", IncidentRuntimeClusterScopeID, "generation-k8s", "derived",
				"kubernetes://prod", "k8s-correlation", observedAt, "1.0.0",
				[]byte(fmt.Sprintf(
					`{"cluster_id":"prod","namespace":"payments","workload_name":%q,`+
						`"workload_object_id":"k8s://prod/apps/v1/deployments/payments/checkout-api",`+
						`"image_ref":"registry.example/checkout@%s","source_digest":%q,"outcome":"exact"}`,
					IncidentRuntimeWorkloadName, IncidentRuntimeDigest, IncidentRuntimeDigest,
				)),
			}},
		},
	}, incidentRoutingAnswers(factColumns, observedAt)...)
}

// incidentRoutingAnswers routes the related-change read (bound by service id
// as $1: one change on the incident's own service, one on another service in
// the same account scope) and the declared, applied and observed PagerDuty
// routing reads.
func incidentRoutingAnswers(factColumns []string, observedAt time.Time) []RoutedQueryAnswer {
	return []RoutedQueryAnswer{
		changeAnswer(factColumns, observedAt, IncidentServiceID, "CHG-OWN-1", IncidentOwnChangeURL),
		changeAnswer(factColumns, observedAt, IncidentOtherServiceID, IncidentForeignChangeID, IncidentForeignChangeURL),
		{
			QueryContains: IncidentDeclaredRoutingQueryFragment,
			Columns: []string{
				"entity_id", "repo_id", "relative_path", "entity_name", "start_line", "end_line", "metadata",
			},
			Rows: [][]driver.Value{{
				"declared-entity", IncidentDeclaredRoutingRepositoryID, IncidentDeclaredRoutingPath,
				"checkout_api", int64(1), int64(12),
				[]byte(`{"source_class":"declared","service_name":"checkout-api","service_name_resolution":"literal",` +
					`"outcome":"exact","declaration_kind":"pagerduty_service"}`),
			}},
			Admit: declaredRoutingGrantAdmits(IncidentDeclaredRoutingRepositoryID),
		},
		{
			QueryContains: IncidentAppliedRoutingQueryFragment,
			Columns:       factColumns,
			Rows: [][]driver.Value{{
				"applied-routing", IncidentAppliedRoutingScopeID, "generation-state", "reported",
				"terraform://secret-team", "applied-routing", observedAt, "1.0.0",
				[]byte(fmt.Sprintf(
					`{"source_class":"applied","source_kind":"terraform_state","outcome":"exact","resource_class":"service",`+
						`"terraform_state_address":%q,"resource_type":"pagerduty_service","resource_name":"LEAKED_STATE_ADDR",`+
						`"module_address":"module.secret_team","provider_address":"registry.terraform.io/pagerduty/pagerduty",`+
						`"scope_id":%q,"state_generation_id":"generation-state","state_lineage":"lineage-1","backend_kind":"s3",`+
						`"locator_hash":"locator-1","declared_match_state":"matched","redaction_state":"none","provider_object_id":"PSVC1"}`,
					IncidentAppliedRoutingStateAddress, IncidentAppliedRoutingScopeID,
				)),
			}},
		},
		{
			QueryContains: IncidentObservedRoutingQueryFragment,
			Columns:       factColumns,
			Rows: [][]driver.Value{
				observedRoutingRow("observed-foreign", IncidentObservedForeignScopeID, IncidentObservedForeignSourceURL, observedAt),
				observedRoutingRow("observed-own", IncidentAnchorScopeID, IncidentObservedOwnSourceURL, observedAt),
			},
			Admit: observedRoutingScopeBound,
			FilterRow: func(args, row []driver.Value) bool {
				scopeID, _ := args[IncidentObservedRoutingScopeArgIndex].(string)
				rowScope, _ := row[1].(string)
				return scopeID == "" || rowScope == scopeID
			},
		},
	}
}

// changeAnswer answers the related-change read bound to serviceID with one
// change.record fact for that service.
func changeAnswer(factColumns []string, observedAt time.Time, serviceID, changeID, sourceURL string) RoutedQueryAnswer {
	return RoutedQueryAnswer{
		QueryContains: IncidentChangeQueryFragment,
		FirstArg:      serviceID,
		Columns:       factColumns,
		Rows: [][]driver.Value{{
			"change-" + changeID, IncidentAnchorScopeID, "generation-1", "reported", sourceURL, changeID,
			observedAt, "1.0.0",
			[]byte(fmt.Sprintf(
				`{"provider":"pagerduty","provider_change_id":%q,"summary":"deploy","services":[{"id":%q}],`+
					`"timestamp":"2026-06-01T11:30:00Z","source_url":%q}`,
				changeID, serviceID, sourceURL,
			)),
		}},
	}
}

// observedRoutingRow is one observed PagerDuty service fact for PSVC1 in
// scopeID, collected from sourceURL.
func observedRoutingRow(factID, scopeID, sourceURL string, observedAt time.Time) []driver.Value {
	return []driver.Value{
		factID, scopeID, "generation-observed", "observed", sourceURL, factID, observedAt, "1.0.0",
		[]byte(fmt.Sprintf(
			`{"provider":"pagerduty","source_class":"observed","source_kind":"pagerduty_api","outcome":"exact",`+
				`"resource_class":"service","provider_object_id":"PSVC1","scope_id":%q,"declared_match_state":"matched",`+
				`"redaction_state":"none","service_id":"PSVC1","status":"active","source_url":%q}`,
			scopeID, sourceURL,
		)),
	}
}

// correlationGrantAdmits mirrors the catalog and CI/CD grant predicate for a
// row whose repository is repositoryID and whose scope no grant names:
// unscoped when both grant arrays are empty, else the repository array must
// hold the row's repository.
func correlationGrantAdmits(repositoryID string) func([]driver.Value) bool {
	return func(args []driver.Value) bool {
		if len(args) <= IncidentCorrelationScopeGrantArgIndex {
			return false
		}
		inRepos, reposEmpty := GrantArrayContains(args[IncidentCorrelationGrantArgIndex], repositoryID)
		_, scopesEmpty := GrantArrayContains(args[IncidentCorrelationScopeGrantArgIndex], "")
		return (reposEmpty && scopesEmpty) || inRepos
	}
}

// declaredRoutingGrantAdmits mirrors the declared-routing pre-LIMIT grant
// predicate (#11852) for a row whose repo_id is repositoryID: unscoped when both
// grant arrays ($3/$4) are empty, else repo_id must be non-empty and appear in
// either grant array.
func declaredRoutingGrantAdmits(repositoryID string) func([]driver.Value) bool {
	return func(args []driver.Value) bool {
		if len(args) <= IncidentDeclaredRoutingScopeGrantArgIndex {
			return false
		}
		inRepos, reposEmpty := GrantArrayContains(args[IncidentDeclaredRoutingGrantArgIndex], repositoryID)
		inScopes, scopesEmpty := GrantArrayContains(args[IncidentDeclaredRoutingScopeGrantArgIndex], repositoryID)
		if reposEmpty && scopesEmpty {
			return true
		}
		return repositoryID != "" && (inRepos || inScopes)
	}
}

func observedRoutingScopeBound(args []driver.Value) bool {
	if len(args) <= IncidentObservedRoutingScopeArgIndex {
		return false
	}
	_, ok := args[IncidentObservedRoutingScopeArgIndex].(string)
	return ok
}

func arrayAdmits(args []driver.Value, index int, id string) bool {
	if len(args) <= index {
		return false
	}
	contains, empty := GrantArrayContains(args[index], id)
	return empty || contains
}

// reviewGrantAdmitsUnscopedOnly models the review-stage grant bridge in the
// routed fake: this fixture seeds no repository fact or external link that
// could authorize a scoped row, so only the unscoped empty-grant call reads.
// A scoped call binds non-empty grant arrays and reads nothing here; the
// live tests prove the granted path against real Postgres.
func reviewGrantAdmitsUnscopedOnly(args []driver.Value) bool {
	if len(args) <= 3 {
		return false
	}
	_, reposEmpty := GrantArrayContains(args[2], "")
	_, scopesEmpty := GrantArrayContains(args[3], "")
	return reposEmpty && scopesEmpty
}

func firstNonEmptyFixture(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
