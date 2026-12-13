// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/capability"
	queryclouddns "github.com/eshu-hq/eshu/go/internal/query/cloud/dns"
	deployconfig "github.com/eshu-hq/eshu/go/internal/query/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/openapi"
	queryownership "github.com/eshu-hq/eshu/go/internal/query/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/query/runtime/declaration"
	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
	computeposture "github.com/eshu-hq/eshu/go/internal/query/security/compute/posture"
	remediationprogress "github.com/eshu-hq/eshu/go/internal/query/security/progress"
	trustedadvisor "github.com/eshu-hq/eshu/go/internal/query/security/trusted/advisor"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	tfcatalog "github.com/eshu-hq/eshu/go/internal/query/terraform/catalog"
)

// WriteJSON writes a JSON response with the given status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	querycontract.WriteJSON(w, status, v)
}

// WriteError writes a JSON error response.
func WriteError(w http.ResponseWriter, status int, message string) {
	querycontract.WriteError(w, status, message)
}

func WriteSuccess(w http.ResponseWriter, r *http.Request, status int, data any, truth *TruthEnvelope) {
	querycontract.WriteSuccess(w, r, status, data, truth)
}

// WriteErrorEnvelope writes an error response using the same envelope/plain split
// as WriteSuccess: a ResponseEnvelope wrapping the error for envelope-accepting
// callers, and the plain error message otherwise. It lets sibling packages return
// a canonical query error (with its code and details) without re-implementing the
// content negotiation.
func WriteErrorEnvelope(w http.ResponseWriter, r *http.Request, status int, errEnv *ErrorEnvelope) {
	querycontract.WriteErrorEnvelope(w, r, status, errEnv)
}

func WriteContractError(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	message string,
	errCode ErrorCode,
	capability string,
	currentProfile QueryProfile,
	requiredProfile QueryProfile,
) {
	querycontract.WriteContractError(w, r, status, message, errCode, capability, currentProfile, requiredProfile)
}

// UnknownFieldSuffix forwards to querycontract.UnknownFieldSuffix.
func UnknownFieldSuffix(err error) string {
	return querycontract.UnknownFieldSuffix(err)
}

// ReadJSON decodes a JSON request body into v.
func ReadJSON(r *http.Request, v any) error {
	return querycontract.ReadJSON(r, v)
}

// QueryParam returns a trimmed query parameter value.
func QueryParam(r *http.Request, key string) string {
	return querycontract.QueryParam(r, key)
}

// QueryParamInt returns a query parameter as int with a default.
func QueryParamInt(r *http.Request, key string, defaultVal int) int {
	return querycontract.QueryParamInt(r, key, defaultVal)
}

// PathParam extracts a path segment by position from a ServeMux pattern.
// For routes like "/api/v0/repositories/{repo_id}/context", use PathParam(r, "repo_id").
func PathParam(r *http.Request, name string) string {
	return querycontract.PathParam(r, name)
}

// APIRouter builds the top-level /api/v0 mux for all query endpoints.
type APIRouter struct {
	Repositories *RepositoryHandler
	Entities     *EntityHandler
	Code         *CodeHandler
	// Language mounts /api/v0/code/language-query. It is a sibling of Code
	// rather than a field CodeHandler builds internally: CodeHandler moved to
	// internal/query/codequery for #6060 (lane A), and that subpackage
	// cannot import package query back to construct a LanguageQueryHandler
	// without an import cycle. APIRouter.Mount mounts it directly instead.
	Language                       *LanguageQueryHandler
	Content                        *ContentHandler
	Infra                          *InfraHandler
	GraphEntityInventory           *GraphEntityInventoryHandler
	CloudInventory                 *CloudInventoryHandler
	CloudDNS                       *queryclouddns.Handler
	SSMHostInventory               *SSMHostInventoryHandler
	CloudRuntimeDrift              *CloudRuntimeDriftHandler
	TerraformConfigStateDrift      *TerraformConfigStateDriftHandler
	TerraformCatalog               *tfcatalog.Handler
	IaC                            *IaCHandler
	Impact                         *ImpactHandler
	Evidence                       *EvidenceHandler
	Documentation                  *DocumentationHandler
	SemanticEvidence               *SemanticEvidenceHandler
	SemanticSearch                 *SemanticSearchHandler
	PackageRegistry                *PackageRegistryHandler
	Dependencies                   *DependenciesHandler
	ManifestDependencies           *manifest.Handler
	CodeownersOwnership            *CodeownersOwnershipHandler
	Ownership                      *queryownership.Handler
	RuntimeDeclarations            *runtimedeclaration.Handler
	DeployConfig                   *deployconfig.Handler
	CICD                           *CICDHandler
	ServiceCatalog                 *ServiceCatalogHandler
	Kubernetes                     *KubernetesHandler
	SecretsIAM                     *SecretsIAMHandler
	Security                       *querysecurity.Handler
	ComputePosture                 *computeposture.Handler
	RemediationProgress            *remediationprogress.Handler
	TrustedAdvisor                 *trustedadvisor.Handler
	ObservabilityCoverage          *ObservabilityCoverageHandler
	ObservabilityAssets            *obsassets.Handler
	Images                         *ImageHandler
	TagHistory                     *TagHistoryHandler
	SupplyChain                    *SupplyChainHandler
	SupplyChainReadModel           *supplyreadmodel.Handler
	Incident                       *IncidentHandler
	WorkItems                      *WorkItemHandler
	Visualization                  *VisualizationHandler
	Freshness                      *FreshnessHandler
	Status                         *StatusHandler
	ComponentExtensions            *ComponentExtensionsHandler
	ExtractionReadiness            *CollectorExtractionReadinessHandler
	FactSchemaVersions             *FactSchemaVersionHandler
	Playbooks                      *QueryPlaybookHandler
	InvestigationWorkflows         *InvestigationWorkflowHandler
	Metrics                        *MetricsHandler
	Capabilities                   *capability.Handler
	SurfaceInventory               *SurfaceInventoryHandler
	Compare                        *CompareHandler
	AdminDeadLetters               *AdminDeadLetterListHandler
	AdminInputInvalidFacts         *AdminInputInvalidFactListHandler
	AdminChangedSincePoisonedLinks *AdminChangedSincePoisonedLinksHandler
	Admin                          *AdminHandler
	AdminRetirement                *AdminRetirementHandler
	AdminTerminalFailure           *AdminTerminalFailureHandler
	Ask                            *AskHandler
	Setup                          *SetupHandler
	LocalIdentity                  *LocalIdentityHandler
	BrowserSessions                *BrowserSessionHandler
	SessionList                    *BrowserSessionListHandler
	AdminIdentityReads             *AdminIdentityReadHandler
	AdminIdentityMutations         *AdminIdentityMutationHandler
	Profile                        *ProfileHandler
	OIDCLogin                      *OIDCLoginHandler
	SAML                           *SAMLHandler
	GitHubLogin                    *GitHubLoginHandler
	AuthProviders                  *AuthProviderListHandler
	AdminProviderConfigReads       *AdminProviderConfigReadHandler
	AdminProviderConfigMutations   *AdminProviderConfigMutationHandler
	SignInPolicyReads              *SignInPolicyReadHandler
	SignInPolicyMutations          *SignInPolicyMutationHandler
}

// Mount registers all query-layer HTTP routes on the given mux.
func (a *APIRouter) Mount(mux *http.ServeMux) {
	// Health
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// OpenAPI spec
	mux.HandleFunc("GET /api/v0/openapi.json", ServeOpenAPI)
	mux.HandleFunc("GET /api/v0/docs", ServeSwaggerUI)
	mux.HandleFunc("GET /api/v0/redoc", ServeReDoc)

	// First-run setup wizard (#4965). Mounted before LocalIdentity so the
	// route table's precedence reads the same as the login-vs-setup story.
	if a.Setup != nil {
		a.Setup.Mount(mux)
	}

	// Browser sessions
	if a.LocalIdentity != nil {
		a.LocalIdentity.Mount(mux)
	}
	if a.BrowserSessions != nil {
		a.BrowserSessions.Mount(mux)
	}
	if a.SessionList != nil {
		a.SessionList.Mount(mux)
	}
	if a.AdminIdentityReads != nil {
		a.AdminIdentityReads.Mount(mux)
	}
	if a.AdminIdentityMutations != nil {
		a.AdminIdentityMutations.Mount(mux)
	}
	if a.AdminProviderConfigReads != nil {
		a.AdminProviderConfigReads.Mount(mux)
	}
	if a.AdminProviderConfigMutations != nil {
		a.AdminProviderConfigMutations.Mount(mux)
	}
	if a.SignInPolicyReads != nil {
		a.SignInPolicyReads.Mount(mux)
	}
	if a.SignInPolicyMutations != nil {
		a.SignInPolicyMutations.Mount(mux)
	}
	if a.Profile != nil {
		a.Profile.Mount(mux)
	}
	if a.OIDCLogin != nil {
		a.OIDCLogin.Mount(mux)
	}
	if a.SAML != nil {
		a.SAML.Mount(mux)
	}
	if a.GitHubLogin != nil {
		a.GitHubLogin.Mount(mux)
	}
	if a.AuthProviders != nil {
		a.AuthProviders.Mount(mux)
	}

	if a.Repositories != nil {
		a.Repositories.Mount(mux)
	}
	if a.Entities != nil {
		a.Entities.Mount(mux)
	}
	if a.Code != nil {
		a.Code.Mount(mux)
	}
	// Language-specific queries. Hoisted out of CodeHandler.Mount for #6060
	// (lane A): CodeHandler now lives in internal/query/codequery, which
	// cannot import package query back to build a LanguageQueryHandler.
	if a.Language != nil {
		a.Language.Mount(mux)
	}
	if a.Content != nil {
		a.Content.Mount(mux)
	}
	if a.Infra != nil {
		a.Infra.Mount(mux)
	}

	// Graph entity inventory (browsable Nodes page)
	if a.GraphEntityInventory != nil {
		a.GraphEntityInventory.Mount(mux)
	}

	// Cloud inventory readback (canonical reducer_cloud_resource_identity rows)
	if a.CloudRuntimeDrift != nil {
		a.CloudRuntimeDrift.Mount(mux)
	}
	// Terraform config-vs-state drift readback (issue #5442): a separate,
	// provider-neutral handler/route/capability from CloudRuntimeDrift and
	// IaC.Management -- config-vs-state drift is not cloud-specific.
	if a.TerraformConfigStateDrift != nil {
		a.TerraformConfigStateDrift.Mount(mux)
	}
	if a.TerraformCatalog != nil {
		a.TerraformCatalog.Mount(mux)
	}
	if a.CloudInventory != nil {
		a.CloudInventory.Mount(mux)
	}
	if a.CloudDNS != nil {
		a.CloudDNS.Mount(mux)
	}
	if a.SSMHostInventory != nil {
		a.SSMHostInventory.Mount(mux)
	}

	// IaC
	if a.IaC != nil {
		a.IaC.Mount(mux)
	}

	// Impact
	if a.Impact != nil {
		a.Impact.Mount(mux)
	}

	// Evidence
	if a.Evidence != nil {
		a.Evidence.Mount(mux)
	}

	// Documentation
	if a.Documentation != nil {
		a.Documentation.Mount(mux)
	}

	// Semantic evidence
	if a.SemanticEvidence != nil {
		a.SemanticEvidence.Mount(mux)
	}

	if a.SemanticSearch != nil {
		a.SemanticSearch.Mount(mux)
	}
	if a.PackageRegistry != nil {
		a.PackageRegistry.Mount(mux)
	}
	if a.Dependencies != nil {
		a.Dependencies.Mount(mux)
	}
	if a.ManifestDependencies != nil {
		a.ManifestDependencies.Mount(mux)
	}
	if a.CodeownersOwnership != nil {
		a.CodeownersOwnership.Mount(mux)
	}
	if a.Ownership != nil {
		a.Ownership.Mount(mux)
	}
	if a.RuntimeDeclarations != nil {
		a.RuntimeDeclarations.Mount(mux)
	}
	if a.DeployConfig != nil {
		a.DeployConfig.Mount(mux)
	}
	if a.CICD != nil {
		a.CICD.Mount(mux)
	}
	if a.ServiceCatalog != nil {
		a.ServiceCatalog.Mount(mux)
	}
	if a.Kubernetes != nil {
		a.Kubernetes.Mount(mux)
	}

	// Secrets / IAM posture
	if a.SecretsIAM != nil {
		a.SecretsIAM.Mount(mux)
	}
	if a.Security != nil {
		a.Security.Mount(mux)
	}
	if a.ComputePosture != nil {
		a.ComputePosture.Mount(mux)
	}
	if a.RemediationProgress != nil {
		a.RemediationProgress.Mount(mux)
	}
	if a.TrustedAdvisor != nil {
		a.TrustedAdvisor.Mount(mux)
	}

	if a.ObservabilityCoverage != nil {
		a.ObservabilityCoverage.Mount(mux)
	}
	if a.ObservabilityAssets != nil {
		a.ObservabilityAssets.Mount(mux)
	}

	// Container images (OCI)
	if a.Images != nil {
		a.Images.Mount(mux)
	}
	if a.TagHistory != nil {
		a.TagHistory.Mount(mux)
	}

	// Supply chain
	if a.SupplyChain != nil {
		a.SupplyChain.Mount(mux)
	}
	if a.SupplyChainReadModel != nil {
		a.SupplyChainReadModel.Mount(mux)
	}

	// Incident context
	if a.Incident != nil {
		a.Incident.Mount(mux)
	}

	// Work items
	if a.WorkItems != nil {
		a.WorkItems.Mount(mux)
	}

	// Visualization packets
	if a.Visualization != nil {
		a.Visualization.Mount(mux)
	}

	// Freshness drilldowns
	if a.Freshness != nil {
		a.Freshness.Mount(mux)
	}

	// Status
	if a.Status != nil {
		a.Status.Mount(mux)
	}

	// Component extensions
	if a.ComponentExtensions != nil {
		a.ComponentExtensions.Mount(mux)
	}
	if a.ExtractionReadiness != nil {
		a.ExtractionReadiness.Mount(mux)
	}
	if a.FactSchemaVersions != nil {
		a.FactSchemaVersions.Mount(mux)
	}

	// Query playbooks
	if a.Playbooks != nil {
		a.Playbooks.Mount(mux)
	}
	if a.InvestigationWorkflows != nil {
		a.InvestigationWorkflows.Mount(mux)
	}

	// Metrics
	if a.Metrics != nil {
		a.Metrics.Mount(mux)
	}

	// Capabilities
	if a.Capabilities != nil {
		a.Capabilities.Mount(mux)
	}

	// Surface inventory
	if a.SurfaceInventory != nil {
		a.SurfaceInventory.Mount(mux)
	}

	// Compare
	if a.Compare != nil {
		a.Compare.Mount(mux)
	}

	// Read-only admin surfaces
	if a.AdminDeadLetters != nil {
		a.AdminDeadLetters.Mount(mux)
	}
	if a.AdminInputInvalidFacts != nil {
		a.AdminInputInvalidFacts.Mount(mux)
	}
	if a.AdminChangedSincePoisonedLinks != nil {
		a.AdminChangedSincePoisonedLinks.Mount(mux)
	}

	// Admin
	if a.Admin != nil {
		a.Admin.Mount(mux)
	}

	// Operator-driven repository retirement trigger (#8602). The leaf owns
	// the mark-fence-purge sequence; the root only mounts it.
	if a.AdminRetirement != nil {
		a.AdminRetirement.Mount(mux)
	}

	// Operator acknowledgement of a collector terminal failure (#8830). The
	// leaf owns the request contract and the audit; the root only mounts it.
	if a.AdminTerminalFailure != nil {
		a.AdminTerminalFailure.Mount(mux)
	}

	// Ask Eshu (default-off; nil Asker returns 503 unavailable)
	if a.Ask != nil {
		a.Ask.Mount(mux)
	}
}

// OpenAPISpec returns the OpenAPI 3.0 specification assembled in internal/query/openapi.
func OpenAPISpec() string {
	return openapi.Spec()
}

// ServeOpenAPI serves the assembled specification as JSON.
func ServeOpenAPI(w http.ResponseWriter, r *http.Request) {
	openapi.ServeSpec(w, r)
}

// ServeSwaggerUI serves a browser UI for exploring the OpenAPI schema.
func ServeSwaggerUI(w http.ResponseWriter, r *http.Request) {
	openapi.ServeSwaggerUI(w, r)
}

// ServeReDoc serves a reader-friendly OpenAPI reference page.
func ServeReDoc(w http.ResponseWriter, r *http.Request) {
	openapi.ServeReDoc(w, r)
}
