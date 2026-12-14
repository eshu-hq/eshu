// api/demoRouter.ts
// The demo-mode request dispatch table: the full if-chain that maps a demo
// request (method + path + params/body) to its response fixture. Split out
// of demoClient.ts and dynamically imported from demoClient.ts's fetcher
// (issue #5139) so the dispatch table itself -- capability names, path
// literals, scope-guard rejection wiring for every surface -- only lands in
// a session that actually issues a demo request, rather than taxing the
// eagerly loaded main bundle (scripts/console-bundle-budget.mjs) for every
// demo session regardless of which surfaces it visits. demoFetcher in
// demoClient.ts still handles the /freshness fast path and the shared
// envelope/demoTruth helpers eagerly, since those are needed for every demo
// response including this router's own results.
import { demoRepositoriesWire } from "./demoFixtures";
import type { EshuEnvelope } from "./envelope";

// HOME_ROUTE_PATHS mirrors demoHomeFixtures.demoHomeRoutes so the Home fixture
// module is only imported for the reads Home issues (demoRouter.test pins the
// two sets equal).
export const HOME_ROUTE_PATHS: ReadonlySet<string> = new Set([
  "/api/v0/ecosystem/overview",
  "/api/v0/index-status",
  "/api/v0/status/collector-readiness",
  "/api/v0/supply-chain/impact/findings/count",
  "/api/v0/documentation/findings/count",
  "/api/v0/query-playbooks",
  "/api/v0/investigation-workflows",
  "/api/v0/catalog",
]);

// REPOSITORY_WORKBENCH_PATH mirrors demoRepositoryWorkbench.isRepositoryWorkbenchPath
// (demoRepositoryWorkbench.test pins them equal) so the router can decide
// without importing the responder module.
export const REPOSITORY_WORKBENCH_PATH =
  /^\/api\/v0\/(?:repositories(?:\/language-inventory|\/by-language(?:\/count)?|\/[^/]+\/(?:tree|content|branches|coverage|context|deployed-infrastructure))?|repository\/manifest-dependencies)$/;

export interface DemoResult {
  readonly capability: string;
  readonly data: unknown;
  readonly error?: EshuEnvelope<unknown>["error"];
}

// demoResponse dispatches a demo request to its response fixture. Each
// surface's fixture module (cloud/IaC, impact, CI/CD, supply-chain,
// operations) is loaded via a dynamic import() scoped to the branch that
// needs it -- so a demo session that never visits a given page never pays
// for its fixture bytes, on top of never paying for this router itself
// until the first demo request (issue #5139).
export async function demoResponse(
  path: string,
  method: string,
  params: URLSearchParams,
  body: unknown,
): Promise<DemoResult | null> {
  if (method === "GET" && HOME_ROUTE_PATHS.has(path)) {
    const { demoHomeResponse } = await import("./demoHomeFixtures");
    return demoHomeResponse(method, path, params);
  }
  // Repository workbench reads (#12804): the list, language inventory,
  // by-language, manifest dependencies, and per-repository tree/content/
  // branches/coverage/context/deployed-infrastructure. Checked before the
  // broad /stats and /story suffix matchers below; the responder honours each
  // route's Go paging contract and loads only when one of these paths is hit.
  if (method === "GET" && REPOSITORY_WORKBENCH_PATH.test(path)) {
    const { repositoryWorkbenchResponse } = await import("./demoRepositoryWorkbench");
    const result = repositoryWorkbenchResponse(path, params, demoRepositoriesWire());
    if (result !== null) {
      return result.status === 200
        ? { capability: result.capability, data: result.data }
        : {
            capability: result.capability,
            data: null,
            error: { code: result.code, message: result.message },
          };
    }
  }
  const serviceRead = /^\/api\/v0\/services\/([^/]+)\/(story|context)$/.exec(path);
  if (method === "GET" && serviceRead !== null) {
    const fixtures = await import("./demoServiceStoryFixtures");
    const serviceName = decodeURIComponent(serviceRead[1] ?? "");
    return serviceRead[2] === "story"
      ? fixtures.demoServiceStory(serviceName)
      : fixtures.demoServiceContext(serviceName, params);
  }
  if (method === "POST" && path === "/api/v0/visualizations/derive") {
    const { demoServiceDerive } = await import("./demoServiceStoryFixtures");
    return demoServiceDerive(body);
  }
  if (method === "GET" && path.endsWith("/stats")) {
    return {
      capability: "repositories.stats",
      data: {
        coverage: { source_backend: "demo_fixture" },
        entity_count: 42,
        entity_types: ["service", "workload", "terraform_resource"],
        file_count: 128,
        languages: ["TypeScript", "Go"],
        repository: { id: repoIdFromStatsPath(path), name: repoNameFromStatsPath(path) },
      },
    };
  }
  if (method === "GET" && path.endsWith("/story")) {
    return {
      capability: "repositories.story",
      data: {
        highlights: [
          "Demo fixture traces checkout code through CI, image, workload, and cloud resources.",
        ],
        repository: { id: repoIdFromStoryPath(path), name: repoNameFromStoryPath(path) },
      },
    };
  }
  if (method === "GET" && path === "/api/v0/cloud/resources") {
    const { filterCloudResources } = await import("./demoCloudFixtures");
    const resources = filterCloudResources(params);
    return {
      capability: "cloud.resources.list",
      data: {
        count: resources.length,
        limit: numberParam(params, "limit", 50),
        resources,
        truncated: false,
      },
    };
  }
  if (method === "GET" && path === "/api/v0/cloud/resources/summary") {
    const { cloudResourceSummaryResponse } = await import("./demoCloudFixtures");
    const summary = cloudResourceSummaryResponse(params);
    if (summary === null) {
      return unsupported(
        "cloud.resources.summary",
        "group_by must be one of: resource_type, provider, account_id, region, management_origin",
      );
    }
    return { capability: "cloud.resources.summary", data: summary };
  }
  if (method === "GET" && path === "/api/v0/cloud/inventory") {
    const { cloudInventoryResponse } = await import("./demoCloudFixtures");
    const result = cloudInventoryResponse(params);
    if ("error" in result) {
      return unsupported("cloud.inventory.list", result.error);
    }
    return { capability: "cloud.inventory.list", data: result.data };
  }
  if (method === "POST" && path === "/api/v0/cloud/runtime-drift/findings") {
    const { cloudDriftResponse, driftScopeMessage, isDemoCloudRuntimeRequest } =
      await import("./demoCloudFixtures");
    if (!isDemoCloudRuntimeRequest(body)) {
      return unsupported("cloud.runtime_drift.findings", driftScopeMessage);
    }
    return { capability: "cloud.runtime_drift.findings", data: cloudDriftResponse() };
  }
  if (method === "POST" && path === "/api/v0/aws/runtime-drift/findings") {
    const { awsDriftResponse, driftScopeMessage, isDemoAwsRuntimeRequest } =
      await import("./demoCloudFixtures");
    if (!isDemoAwsRuntimeRequest(body)) {
      return unsupported("aws.runtime_drift.findings", driftScopeMessage);
    }
    return { capability: "aws.runtime_drift.findings", data: awsDriftResponse() };
  }
  if (method === "POST" && path === "/api/v0/iac/unmanaged-resources") {
    const { isDemoAwsRuntimeRequest, unmanagedResourcesResponse, unmanagedResourcesScopeMessage } =
      await import("./demoCloudFixtures");
    if (!isDemoAwsRuntimeRequest(body)) {
      return unsupported("iac.unmanaged_resources.list", unmanagedResourcesScopeMessage);
    }
    return { capability: "iac.unmanaged_resources.list", data: unmanagedResourcesResponse() };
  }
  if (method === "POST" && path === "/api/v0/iac/terraform-import-plan/candidates") {
    const { importPlanCandidatesResponse, importPlanScopeMessage, isDemoAwsRuntimeRequest } =
      await import("./demoCloudFixtures");
    if (!isDemoAwsRuntimeRequest(body)) {
      return unsupported("iac.terraform_import_plan.candidates", importPlanScopeMessage);
    }
    return {
      capability: "iac.terraform_import_plan.candidates",
      data: importPlanCandidatesResponse(),
    };
  }
  if (method === "POST" && path === "/api/v0/iac/management-status/explain") {
    const { isDemoAwsRuntimeRequest, managementExplanation, managementStatusScopeMessage } =
      await import("./demoCloudFixtures");
    if (!isDemoAwsRuntimeRequest(body)) {
      return unsupported("iac.management_status.explain", managementStatusScopeMessage);
    }
    return { capability: "iac.management_status.explain", data: managementExplanation };
  }
  if (method === "POST" && path === "/api/v0/terraform/config-state-drift/findings") {
    const { terraformConfigStateDriftModel } = await import("./demoTerraformDriftFixtures");
    return invalidOr(
      "terraform_config_state_drift.findings.list",
      terraformConfigStateDriftModel(body),
    );
  }
  if (method === "GET" && path === "/api/v0/investigations/drift/packet") {
    const { driftPacketModel } = await import("./demoDriftPacketFixture");
    return invalidOr("cloud_runtime_drift.readback.list", driftPacketModel(params));
  }
  if (
    method === "GET" &&
    (path === "/api/v0/terraform/providers" || path === "/api/v0/terraform/modules")
  ) {
    const { terraformCatalogResponse } = await import("./demoTerraformCatalog");
    const capability =
      path === "/api/v0/terraform/providers"
        ? "terraform_catalog.providers.list"
        : "terraform_catalog.modules.list";
    const result = terraformCatalogResponse(path, params);
    if (result === null) return null;
    if (!result.ok) {
      return {
        capability,
        data: null,
        error: { code: "invalid_argument", message: result.detail },
      };
    }
    return { capability, data: result.data };
  }
  if (method === "POST" && path === "/api/v0/impact/blast-radius") {
    const { blastRadius, impactScopeMessage, isDemoImpactRequest } =
      await import("./demoImpactFixtures");
    if (!isDemoImpactRequest(body)) {
      return unsupported("impact.blast_radius", impactScopeMessage);
    }
    return { capability: "impact.blast_radius", data: blastRadius };
  }
  if (method === "POST" && path === "/api/v0/impact/change-surface/investigate") {
    const { changeSurface, impactScopeMessage, isDemoImpactRequest } =
      await import("./demoImpactFixtures");
    if (!isDemoImpactRequest(body)) {
      return unsupported("impact.change_surface.investigate", impactScopeMessage);
    }
    return { capability: "impact.change_surface.investigate", data: changeSurface };
  }
  if (method === "POST" && path === "/api/v0/impact/trace-deployment-chain") {
    const { deploymentTrace, deploymentTraceScopeMessage, isDemoImpactRequest } =
      await import("./demoImpactFixtures");
    if (!isDemoImpactRequest(body)) {
      return unsupported("impact.deployment_chain.trace", deploymentTraceScopeMessage);
    }
    return { capability: "impact.deployment_chain.trace", data: deploymentTrace };
  }
  if (method === "GET" && path === "/api/v0/ci-cd/run-correlations/count") {
    const { cicdCount, cicdScopeMessage, isDemoCicdQuery } = await import("./demoCicdFixtures");
    if (!isDemoCicdQuery(params)) {
      return unsupported("ci_cd.run_correlations.count", cicdScopeMessage);
    }
    return { capability: "ci_cd.run_correlations.count", data: cicdCount };
  }
  if (method === "GET" && path === "/api/v0/ci-cd/run-correlations/inventory") {
    const { cicdScopeMessage, demoCicdInventoryResponse, isDemoCicdQuery } =
      await import("./demoCicdFixtures");
    if (!isDemoCicdQuery(params)) {
      return unsupported("ci_cd.run_correlations.inventory", cicdScopeMessage);
    }
    return invalidOr("ci_cd.run_correlations.inventory", demoCicdInventoryResponse(params));
  }
  if (method === "GET" && path === "/api/v0/ci-cd/run-correlations") {
    const { cicdList, cicdScopeMessage, isDemoCicdQuery } = await import("./demoCicdFixtures");
    if (!isDemoCicdQuery(params)) {
      return unsupported("ci_cd.run_correlations.list", cicdScopeMessage);
    }
    return { capability: "ci_cd.run_correlations.list", data: cicdList };
  }
  if (method === "GET" && path === "/api/v0/ci-cd/runs") {
    const { demoCicdRunsResponse } = await import("./demoCicdFixtures");
    return invalidOr("ci_cd.runs.list", demoCicdRunsResponse(params));
  }
  if (method === "GET" && path === "/api/v0/ci-cd/deployments") {
    const { demoCicdDeploymentsResponse } = await import("./demoCicdFixtures");
    return invalidOr("ci_cd.deployments.list", demoCicdDeploymentsResponse(params));
  }
  if (
    method === "GET" &&
    (path === "/api/v0/images" ||
      path === "/api/v0/images/tag-history" ||
      path.startsWith("/api/v0/supply-chain/container-images/identities"))
  ) {
    const { demoImagesResponse } = await import("./demoImagesFixtures");
    const result = demoImagesResponse(path, params);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (
    method === "GET" &&
    (path === "/api/v0/supply-chain/sbom-components" ||
      path.startsWith("/api/v0/supply-chain/sbom-attestations/attachments"))
  ) {
    const { demoSbomResponse } = await import("./demoSbomFixtures");
    const result = demoSbomResponse(path, params);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (method === "GET" && path === "/api/v0/ecosystem/dependency-graph") {
    const { demoEcosystemDependencyGraph } = await import("./demoSupplyChainFixtures");
    return {
      capability: "platform_impact.context_overview",
      data: demoEcosystemDependencyGraph(params.get("scope") ?? "connected"),
    };
  }
  if (method === "GET" && path === "/api/v0/dependencies") {
    const { dependencyList } = await import("./demoSupplyChainFixtures");
    return { capability: "dependencies.list", data: dependencyList };
  }
  if (method === "GET" && path === "/api/v0/status/operations") {
    const { operationsBoardWire } = await import("./demoOperationsFixture");
    return { capability: "operations.status", data: operationsBoardWire() };
  }
  if (
    method === "GET" &&
    (path === "/api/v0/security/findings" ||
      path === "/api/v0/security/findings/summary" ||
      path === "/api/v0/supply-chain/code-scanning/alerts" ||
      path === "/api/v0/supply-chain/secret-scanning/alerts")
  ) {
    const { demoFindingsResponse } = await import("./demoFindingsFixtures");
    const result = demoFindingsResponse(path, params);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (
    method === "GET" &&
    (path === "/api/v0/security/compute-posture/summary" ||
      path === "/api/v0/security/compute-posture" ||
      path === "/api/v0/security/network/security-groups" ||
      path === "/api/v0/security/edge/cloudflare")
  ) {
    const { demoExposureResponse } = await import("./demoExposureFixtures");
    const result = demoExposureResponse(path, params);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (method === "GET" && path === "/api/v0/security/toxic-combinations") {
    const { demoToxicCombinations } = await import("./demoSecurityCommandFixtures");
    return { capability: "security.toxic_combinations.list", data: demoToxicCombinations };
  }
  if (method === "POST" && path === "/api/v0/impact/host-blast-radius") {
    const { demoHostBlastRadius } = await import("./demoSecurityCommandFixtures");
    return { capability: "impact.host_blast_radius", data: demoHostBlastRadius };
  }
  if (method === "GET" && path === "/api/v0/security/remediation/top-actions") {
    const { demoRemediationActions } = await import("./demoSecurityCommandFixtures");
    return { capability: "security.remediation.actions", data: demoRemediationActions };
  }
  if (method === "GET" && path.startsWith("/api/v0/supply-chain/security-alerts/reconciliations")) {
    const { demoDependabotReconciliations } = await import("./demoSecurityCommandFixtures");
    return {
      capability: "supply_chain.security_alert_reconciliations",
      data: demoDependabotReconciliations,
    };
  }
  if (method === "POST" && path === "/api/v0/runtime-declarations/query") {
    const { demoRuntimeDeclarations } = await import("./demoSecurityCommandFixtures");
    return { capability: "runtime_declaration.version.list", data: demoRuntimeDeclarations };
  }
  if (method === "GET" && path.startsWith("/api/v0/investigations/services/")) {
    const { demoServiceReportResponse } = await import("./demoServiceReportFixtures");
    const result = demoServiceReportResponse(path, params);
    if (result === null) return null;
    if (!result.ok) {
      return {
        capability: result.capability,
        data: null,
        error: { code: result.code, message: result.detail },
      };
    }
    return { capability: result.capability, data: result.data };
  }
  if (method === "GET" && path === "/api/v0/security/posture") {
    const { demoSecurityPosture } = await import("./demoSecurityCommandFixtures");
    return { capability: "security.posture", data: demoSecurityPosture };
  }
  if (method === "GET" && path === "/api/v0/status/collectors") {
    const { demoCollectorsStatus } = await import("./demoSecurityCommandFixtures");
    return { capability: "status.collectors", data: demoCollectorsStatus };
  }
  if (method === "GET" && path === "/api/v0/status/operator-control-plane") {
    const { demoOperatorControlPlane } = await import("./demoSecurityCommandFixtures");
    return { capability: "status.operator_control_plane", data: demoOperatorControlPlane };
  }
  if (method === "POST" && path === "/api/v0/code/security/secrets/investigate") {
    const { demoHardcodedSecrets } = await import("./demoSecurityCommandFixtures");
    return { capability: "code.security.secrets.investigate", data: demoHardcodedSecrets };
  }
  if (method === "GET" && path === "/api/v0/supply-chain/impact/inventory") {
    const fixtures = await import("./demoSecurityCommandFixtures");
    const groupBy = params.get("group_by");
    return {
      capability: "supply_chain.impact.inventory",
      data:
        groupBy === "ecosystem"
          ? fixtures.demoSupplyChainEcosystemInventory
          : fixtures.demoSupplyChainCveInventory,
    };
  }
  if (method === "GET" && path.startsWith("/api/v0/supply-chain/vulnerabilities/")) {
    const advisoryId = decodeURIComponent(
      path.slice("/api/v0/supply-chain/vulnerabilities/".length),
    );
    const { demoVulnerabilityDetail } = await import("./demoVulnDetailFixtures");
    const row = demoVulnerabilityDetail(advisoryId);
    if (row === null) {
      return {
        capability: "supply_chain.advisory_evidence.list",
        data: null,
        error: {
          code: "not_found",
          message: `vulnerability ${advisoryId} not found in demo corpus`,
        },
      };
    }
    return { capability: "supply_chain.advisory_evidence.list", data: row };
  }
  if (method === "GET" && path === "/api/v0/supply-chain/impact/findings") {
    if (params.has("cve_id") || params.has("advisory_id")) {
      const { demoImpactFindingsForAdvisory } = await import("./demoVulnDetailFixtures");
      return {
        capability: "supply_chain.impact.findings",
        data: demoImpactFindingsForAdvisory(params),
      };
    }
    const { demoSupplyChainKevFindings } = await import("./demoSecurityCommandFixtures");
    return { capability: "supply_chain.impact.findings", data: demoSupplyChainKevFindings };
  }
  if (method === "GET" && path === "/api/v0/investigations/supply-chain/impact/packet") {
    const { demoSupplyChainImpactPacket } = await import("./demoVulnCorrelationFixtures");
    return {
      capability: "supply_chain.impact_explanation.read",
      data: demoSupplyChainImpactPacket(params),
    };
  }
  if (
    method === "GET" &&
    path.startsWith("/api/v0/security/cve/") &&
    path.endsWith("/correlation")
  ) {
    const cveId = decodeURIComponent(
      path.slice("/api/v0/security/cve/".length, path.length - "/correlation".length),
    );
    const { demoCveCorrelationForId } = await import("./demoVulnCorrelationFixtures");
    return invalidOr("security.cve.correlation", demoCveCorrelationForId(cveId));
  }
  if (
    (method === "POST" &&
      (path === "/api/v0/code/call-chain" ||
        path === "/api/v0/code/call-chain/compare" ||
        path === "/api/v0/code/routes/callers" ||
        path === "/api/v0/code/divergence/findings" ||
        path === "/api/v0/code/divergence/report" ||
        path === "/api/v0/code/divergence/investigate" ||
        path === "/api/v0/code/flow/cfg-summary" ||
        path === "/api/v0/code/flow/pdg-summary" ||
        path === "/api/v0/code/flow/reaching-def" ||
        path === "/api/v0/code/flow/taint-path")) ||
    (method === "GET" && path === "/api/v0/semantic/code-hints")
  ) {
    const { demoCodeWorkbenchResponse } = await import("./demoCodeWorkbenchFixtures");
    const result = demoCodeWorkbenchResponse(path, method, params, body);
    if (result === null) return null;
    return result.error
      ? { capability: result.capability, data: null, error: result.error }
      : { capability: result.capability, data: result.data };
  }
  if (method === "GET" && path.startsWith("/api/v0/secrets-iam/")) {
    const { demoSecretsIamResponse } = await import("./demoSecretsIamFixtures");
    const result = demoSecretsIamResponse(path, params);
    if (result === null) return null;
    return invalidOr(result.capability, result);
  }
  if (
    method === "GET" &&
    (path === "/api/v0/service-catalog/correlations" || path === "/api/v0/codeowners/ownership")
  ) {
    const { demoCatalogWorkbenchResponse } = await import("./demoCatalogWorkbenchFixtures");
    const result = demoCatalogWorkbenchResponse(path, params);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (
    method === "POST" &&
    (path === "/api/v0/code/dead-code" ||
      path === "/api/v0/code/dead-code/cross-repo" ||
      path === "/api/v0/code/dead-code/investigate")
  ) {
    const { demoDeadCodeResponse } = await import("./demoDeadCodeFixtures");
    const result = demoDeadCodeResponse(path, body);
    return result === null ? null : invalidOr(result.capability, result);
  }
  if (
    method === "POST" &&
    (path === "/api/v0/relationships/catalog" || path === "/api/v0/relationships/edges")
  ) {
    const { relationshipsWorkbenchResponse } = await import("./demoRelationshipsWorkbench");
    const result = relationshipsWorkbenchResponse(path, body);
    if (result === null) return null;
    return result.status === 200
      ? { capability: result.capability, data: result.data }
      : {
          capability: result.capability,
          data: null,
          error: { code: result.code, message: result.message },
        };
  }
  return null;
}

function unsupported(capability: string, message: string): DemoResult {
  return {
    capability,
    data: null,
    error: {
      code: "demo_fixture_scope_not_covered",
      message,
    },
  };
}

// invalidOr maps a shared request model's verdict onto a demo result: a
// validation failure becomes an invalid_argument envelope error carrying the
// server-parity detail string.
function invalidOr(
  capability: string,
  result:
    | { readonly ok: true; readonly data: unknown }
    | { readonly ok: false; readonly detail: string },
): DemoResult {
  if (!result.ok) {
    return { capability, data: null, error: { code: "invalid_argument", message: result.detail } };
  }
  return { capability, data: result.data };
}

function numberParam(params: URLSearchParams, name: string, fallback: number): number {
  const value = Number(params.get(name));
  return Number.isFinite(value) && value > 0 ? value : fallback;
}

function repoIdFromStatsPath(path: string): string {
  return decodeURIComponent(path.replace("/api/v0/repositories/", "").replace("/stats", ""));
}

function repoNameFromStatsPath(path: string): string {
  return repoIdFromStatsPath(path).replace("repository:", "");
}

function repoIdFromStoryPath(path: string): string {
  return decodeURIComponent(path.replace("/api/v0/repositories/", "").replace("/story", ""));
}

function repoNameFromStoryPath(path: string): string {
  return repoIdFromStoryPath(path).replace("repository:", "");
}
