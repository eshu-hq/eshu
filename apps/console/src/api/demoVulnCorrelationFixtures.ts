// api/demoVulnCorrelationFixtures.ts
// Dynamically imported demo builders for:
//   - GET /api/v0/security/cve/{cve_id}/correlation
//   - GET /api/v0/investigations/supply-chain/impact/packet
// Split from demoVulnDetailFixtures.ts so every fixture module stays well under
// the 450-line budget.

import { DEMO_ADVISORY_FINDINGS } from "./demoVulnDetailFixtures";

const DEMO_CVE_RE = /^CVE-\d{4}-\d{4,}$/i;

export function demoCveCorrelationForId(
  rawCveId: string,
):
  | { readonly ok: true; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly detail: string } {
  const cveId = rawCveId.trim().toUpperCase();
  if (!DEMO_CVE_RE.test(cveId)) {
    return {
      ok: false,
      detail: "cve_id must be a valid CVE identifier like CVE-YYYY-NNNN (at least 4 digits)",
    };
  }
  const findings = DEMO_ADVISORY_FINDINGS.filter((row) => row.cve_id.toUpperCase() === cveId);
  const affected = findings.filter((row) => !row.impact_status.startsWith("not_affected"));
  const repoCount = new Set(affected.map((row) => row.repository_id)).size;
  const isFlagship = cveId === "CVE-2025-55182";
  const cloudRuntime = isFlagship
    ? [
        {
          uid: `cloud:${cveId}:1`,
          provider: "aws",
          source_service: "inspector2",
          account_id: "111111111111",
          account_name: "prod",
          region: "us-east-1",
          finding_id: `insp:${cveId}:1`,
          finding_type: "PACKAGE_VULNERABILITY",
          severity_label: "CRITICAL",
          record_state: "ACTIVE",
          title: `Inspector2 finding on checkout-edge-01 (${cveId})`,
          affected_resources: [{ resource_id: "i-demo0001" }],
        },
      ]
    : [];
  const blastRadius = isFlagship
    ? [
        {
          finding_uid: `toxic:${cveId}:1`,
          rule_id: "internet-exposed-admin-host",
          title: "Internet-exposed host running vulnerable container",
          severity: "CRITICAL",
          risk_score: 94,
          factor_count: 3,
          host_uid: "aws:ec2:i-demo0001",
          account_id: "111111111111",
          region: "us-east-1",
        },
      ]
    : [];
  return {
    ok: true,
    data: {
      cve_id: cveId,
      vulnerability: {
        cve_id: cveId,
        canonical_ids: [cveId],
        severity_label: isFlagship ? "CRITICAL" : "HIGH",
        cvss_score: isFlagship ? 9.8 : 8.1,
        known_exploited: isFlagship,
        sources: isFlagship ? ["nvd", "ghsa"] : ["nvd"],
      },
      code_impact: findings,
      security_alerts: isFlagship
        ? [
            {
              reconciliation_id: `rec:${cveId}:1`,
              provider: "github_dependabot",
              provider_alert_id: "101",
              provider_state: "open",
              repository_id: "repository:checkout-service",
              repository_name: "acme/checkout-service",
              package_name: "react-server-dom",
              severity: "CRITICAL",
              reconciliation_status: "matched",
            },
          ]
        : [],
      containers_and_sboms: { container_images: [], sbom_attachments: [] },
      cloud_runtime: cloudRuntime,
      blast_radius: blastRadius,
      missing_bridges: isFlagship
        ? [
            {
              stage: "containers_and_sboms",
              code: "no_container_image_link",
              detail: "no container image digest matched in demo corpus",
            },
          ]
        : [
            {
              stage: "cloud_runtime",
              code: "no_cloud_findings",
              detail: `no cloud runtime findings linked to ${cveId} in demo corpus`,
            },
          ],
      summary: {
        code_repos_count: repoCount,
        alerts_count: isFlagship ? 1 : 0,
        container_images_count: 0,
        sbom_attachments_count: 0,
        cloud_findings_count: cloudRuntime.length,
        cloud_accounts: isFlagship ? ["111111111111"] : [],
        toxic_hosts_count: blastRadius.length,
        correlates_code_and_cloud: repoCount > 0 && cloudRuntime.length > 0,
      },
      scoped: false,
    },
  };
}

export function demoSupplyChainImpactPacket(params: URLSearchParams): Record<string, unknown> {
  const cveId = (params.get("cve_id") ?? "").trim();
  const advisoryId = (params.get("advisory_id") ?? "").trim();
  const packageId = (params.get("package_id") ?? "pkg:npm/react-server-dom").trim();
  const target = cveId || advisoryId || "CVE-2025-55182";
  return {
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
      summary: `Demo supply-chain impact for ${target} (${packageId}) is supported by fixture facts.`,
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
  };
}
