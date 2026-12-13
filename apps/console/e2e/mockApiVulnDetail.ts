// mockApiVulnDetail.ts — Wire-faithful Playwright mock handlers for the
// 3-tab Vulnerability Detail Workbench:
//   - GET /api/v0/supply-chain/vulnerabilities/{id}
//   - GET /api/v0/supply-chain/impact/findings (ONLY when cve_id or advisory_id is set)
//   - GET /api/v0/investigations/supply-chain/impact/packet
//   - GET /api/v0/security/cve/{cve_id}/correlation

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  MOCK_VULN_ADVISORIES,
  MOCK_VULN_IMPACT_FINDINGS,
  type MockVulnImpactRow,
} from "./mockApiVulnDetailFixtures.ts";

export { MOCK_VULN_ADVISORIES, MOCK_VULN_IMPACT_FINDINGS };
export type { MockVulnImpactRow };

export interface VulnDetailMockResult {
  readonly status: number;
  readonly body: Record<string, unknown>;
}

const CVE_PATTERN = /^CVE-\d{4}-\d{4,}$/i;

export function vulnDetailMockResponse(
  path: string,
  method: string,
  params: URLSearchParams,
): VulnDetailMockResult | null {
  if (method !== "GET") return null;

  if (path.startsWith("/api/v0/supply-chain/vulnerabilities/")) {
    const rawId = path.slice("/api/v0/supply-chain/vulnerabilities/".length);
    const advisoryId = decodeURIComponent(rawId).trim();
    if (!advisoryId) {
      return { status: 400, body: { error: "Bad Request", detail: "advisory_id is required" } };
    }
    const row = lookupAdvisory(advisoryId);
    if (!row) {
      return { status: 404, body: { error: "Not Found", detail: "vulnerability not found" } };
    }
    return ok(row, "supply_chain.advisory_evidence.list");
  }

  // Only intercept /supply-chain/impact/findings when advisory-scoped; leave
  // boot-time impact_status= queries in mockApi.ts untouched.
  if (
    path === "/api/v0/supply-chain/impact/findings" &&
    (params.has("cve_id") || params.has("advisory_id"))
  ) {
    return impactFindingsResponse(params);
  }

  if (path === "/api/v0/investigations/supply-chain/impact/packet") {
    return impactPacketResponse(params);
  }

  if (path.startsWith("/api/v0/security/cve/") && path.endsWith("/correlation")) {
    const rawCve = path.slice("/api/v0/security/cve/".length, path.length - "/correlation".length);
    const cveId = decodeURIComponent(rawCve).trim();
    if (!CVE_PATTERN.test(cveId)) {
      return {
        status: 400,
        body: {
          error: "Bad Request",
          detail: "cve_id must be a valid CVE identifier like CVE-YYYY-NNNN (at least 4 digits)",
        },
      };
    }
    return correlationResponse(cveId.toUpperCase());
  }

  return null;
}

export async function handleVulnDetailRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const result = vulnDetailMockResponse(path, method, params);
  if (result === null) return false;
  await route.fulfill({
    status: result.status,
    contentType: "application/json",
    body: JSON.stringify(result.body),
  });
  return true;
}

function ok(data: unknown, capability: string): VulnDetailMockResult {
  return { status: 200, body: envelope(data, capability) as unknown as Record<string, unknown> };
}

function lookupAdvisory(id: string): Record<string, unknown> | null {
  if (MOCK_VULN_ADVISORIES[id]) return MOCK_VULN_ADVISORIES[id];
  const upper = id.toUpperCase();
  for (const [key, row] of Object.entries(MOCK_VULN_ADVISORIES)) {
    if (key.toUpperCase() === upper) return row;
    const cves = (row.cve_ids as readonly string[] | undefined) ?? [];
    const ghsas = (row.ghsa_ids as readonly string[] | undefined) ?? [];
    if (
      cves.some((c) => c.toUpperCase() === upper) ||
      ghsas.some((g) => g.toUpperCase() === upper)
    ) {
      return row;
    }
  }
  return null;
}

function projectImpactRow(row: MockVulnImpactRow, detailMode: string): Record<string, unknown> {
  if (detailMode === "handles") {
    const {
      service_ids: _serviceIds,
      workload_ids: _workloadIds,
      environments: _environments,
      ...handle
    } = row;
    void _serviceIds;
    void _workloadIds;
    void _environments;
    return handle;
  }
  return { ...row };
}

function impactFindingsResponse(params: URLSearchParams): VulnDetailMockResult {
  const rawLimit = (params.get("limit") ?? "").trim();
  if (rawLimit === "") {
    return { status: 400, body: { error: "Bad Request", detail: "limit is required" } };
  }
  const limit = /^\d+$/.test(rawLimit) ? Number(rawLimit) : NaN;
  if (!Number.isInteger(limit) || limit <= 0 || limit > 200) {
    return {
      status: 400,
      body: { error: "Bad Request", detail: "limit must be between 1 and 200" },
    };
  }
  const rawDetail = (params.get("detail") ?? "").trim();
  const detailMode = rawDetail === "" ? "full" : rawDetail;
  if (detailMode !== "handles" && detailMode !== "summary" && detailMode !== "full") {
    return {
      status: 400,
      body: {
        data: null,
        error: {
          code: "invalid_argument",
          message: "detail must be one of: handles, summary, full",
          capability: "supply_chain.impact.findings",
        },
        truth: null,
      },
    };
  }

  const cveId = (params.get("cve_id") ?? "").trim().toUpperCase();
  const advisoryId = (params.get("advisory_id") ?? "").trim().toUpperCase();
  const packageId = (params.get("package_id") ?? "").trim().toLowerCase();
  const afterId = (params.get("after_finding_id") ?? "").trim();

  const matched = MOCK_VULN_IMPACT_FINDINGS.filter((row) => {
    const idMatch =
      (cveId !== "" && row.cve_id.toUpperCase() === cveId) ||
      (advisoryId !== "" &&
        (row.advisory_id.toUpperCase() === advisoryId || row.cve_id.toUpperCase() === advisoryId));
    if (!idMatch) return false;
    if (
      packageId !== "" &&
      row.package_id.toLowerCase() !== packageId &&
      row.package_name.toLowerCase() !== packageId
    ) {
      return false;
    }
    return afterId === "" || row.finding_id > afterId;
  });

  const page = matched.slice(0, limit);
  const truncated = matched.length > limit;
  const last = page[page.length - 1];
  return ok(
    {
      findings: page.map((row) => projectImpactRow(row, detailMode)),
      count: page.length,
      limit,
      truncated,
      ...(truncated && last ? { next_cursor: { after_finding_id: last.finding_id } } : {}),
    },
    "supply_chain.impact.findings",
  );
}

function impactPacketResponse(params: URLSearchParams): VulnDetailMockResult {
  const cveId = (params.get("cve_id") ?? "").trim();
  const advisoryId = (params.get("advisory_id") ?? "").trim();
  const packageId = (params.get("package_id") ?? "sample-lib").trim();
  const target = cveId || advisoryId || "CVE-2024-0001";
  return ok(
    {
      schema: "investigation_evidence_packet.v2",
      packet_id: `investigation-evidence-packet:${target}:${packageId}`,
      identity: {
        family: "supply_chain_impact",
        scope: {
          ...(cveId ? { cve_id: cveId } : { advisory_id: advisoryId }),
          package_id: packageId,
        },
      },
      answer: {
        summary: `Supply-chain impact for ${target} (${packageId}) is supported by source facts.`,
        supported: true,
        truth_class: "exact",
      },
      bounds: { max_source_facts: 50, truncated: false },
      graph_answers: [{ id: `graph:${target}:1`, present: true, relation: "AFFECTED_BY" }],
      reducer_decisions: [{ id: `decision:${target}:1`, state: "admitted" }],
      source_facts: [{ evidence_family: "supply_chain", fact_id: `fact:supply:${target}:1` }],
      missing_evidence: [],
      redaction: { profile: "share_safe_v2" },
      reproduce: [{ kind: "http", route: "/api/v0/investigations/supply-chain/impact/packet" }],
      validation: { valid: true },
    },
    "supply_chain.impact_explanation.read",
  );
}

function correlationResponse(cveId: string): VulnDetailMockResult {
  const findings = MOCK_VULN_IMPACT_FINDINGS.filter((f) => f.cve_id.toUpperCase() === cveId);
  const affected = findings.filter((f) => !f.impact_status.startsWith("not_affected"));
  const repoCount = new Set(affected.map((f) => f.repository_id)).size;
  return ok(
    {
      cve_id: cveId,
      vulnerability: {
        cve_id: cveId,
        canonical_ids: [cveId],
        ghsa_ids: ["GHSA-0001-aaaa-bbbb"],
        osv_ids: [`OSV-${cveId.slice(4)}`],
        severity_label: "HIGH",
        cvss_score: 8.1,
        cvss_vector: "CVSS:3.1/AV:N/AC:H/PR:N/UI:N/S:U/C:H/I:H/A:H",
        known_exploited: cveId === "CVE-2024-0001",
        sources: ["nvd", "ghsa"],
        fixed_versions: ["2.0.1"],
      },
      code_impact: findings.map((f) => ({
        finding_id: f.finding_id,
        repository_id: f.repository_id,
        repository_name: f.repository_name,
        package_id: f.package_id,
        package_name: f.package_name,
        ecosystem: f.ecosystem,
        observed_version: f.observed_version,
        fixed_version: f.fixed_version,
        impact_status: f.impact_status,
        priority_bucket: f.priority_bucket,
        priority_score: f.priority_score,
        known_exploited: f.known_exploited,
        runtime_reachability: f.runtime_reachability,
        environments: f.environments,
      })),
      security_alerts: [
        {
          reconciliation_id: `rec:${cveId}:1`,
          provider: "github_dependabot",
          provider_alert_id: "101",
          provider_state: "open",
          repository_id: "repository:checkout-service",
          repository_name: "acme/checkout-service",
          package_name: "sample-lib",
          manifest_path: "package-lock.json",
          severity: "HIGH",
          reconciliation_status: "matched",
          source_url: "https://github.com/acme/checkout-service/security/dependabot/101",
        },
      ],
      containers_and_sboms: {
        container_images: [
          {
            identity_id: `img:${cveId}:1`,
            digest: "sha256:abc1234567890",
            image_ref: "ghcr.io/acme/checkout-service:1.4.2",
            source_repository_ids: ["repository:checkout-service"],
            source_revision: "7f4e9b1",
            outcome: "exact",
          },
        ],
        sbom_attachments: [
          {
            attachment_id: `sbom:${cveId}:1`,
            subject_digest: "sha256:abc1234567890",
            attachment_status: "attached",
            verification_status: "verified",
            artifact_kind: "sbom",
            format: "cyclonedx",
            component_count: 118,
          },
        ],
      },
      cloud_runtime: [
        {
          uid: `cloud:${cveId}:1`,
          provider: "aws",
          source_service: "inspector2",
          account_id: "111111111111",
          account_name: "prod",
          region: "us-east-1",
          finding_id: `insp:${cveId}:1`,
          finding_type: "PACKAGE_VULNERABILITY",
          severity_label: "HIGH",
          record_state: "ACTIVE",
          title: `${cveId} detected in checkout-service container`,
          affected_resources: [{ resource_id: "i-demo0001" }],
        },
      ],
      blast_radius: [
        {
          finding_uid: `toxic:${cveId}:1`,
          rule_id: "internet-exposed-admin-host",
          title: "Internet-exposed host running vulnerable container",
          severity: "CRITICAL",
          risk_score: 92,
          factor_count: 3,
          host_uid: "aws:ec2:i-demo0001",
          account_id: "111111111111",
          region: "us-east-1",
        },
      ],
      missing_bridges: [
        {
          stage: "runtime_workload",
          code: "no_k8s_workload_link",
          detail: "no verified Kubernetes workload link attached to affected findings",
        },
      ],
      summary: {
        code_repos_count: repoCount,
        alerts_count: 1,
        container_images_count: 1,
        sbom_attachments_count: 1,
        cloud_findings_count: 1,
        cloud_accounts: ["111111111111"],
        toxic_hosts_count: 1,
        correlates_code_and_cloud: repoCount > 0,
      },
      scoped: false,
    },
    "security.cve.correlation",
  );
}
