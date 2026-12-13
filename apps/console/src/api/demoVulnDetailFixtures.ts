// api/demoVulnDetailFixtures.ts
// Dynamically imported demo fixtures for GET /api/v0/supply-chain/vulnerabilities/{id}
// and advisory-scoped GET /api/v0/supply-chain/impact/findings so the initial demo
// bundle stays small while /vulnerabilities/:id works end-to-end in demo mode.

interface DemoImpactRow {
  readonly finding_id: string;
  readonly cve_id: string;
  readonly advisory_id: string;
  readonly repository_id: string;
  readonly repository_name: string;
  readonly service_ids: readonly string[];
  readonly workload_ids: readonly string[];
  readonly package_id: string;
  readonly package_name: string;
  readonly ecosystem: string;
  readonly observed_version: string;
  readonly fixed_version: string;
  readonly impact_status: string;
  readonly priority_bucket: string;
  readonly priority_score: number;
  readonly known_exploited: boolean;
  readonly runtime_reachability: string;
  readonly environments: readonly string[];
}

const DEMO_ADVISORIES: Readonly<Record<string, Record<string, unknown>>> = {
  "CVE-2025-55182": {
    advisory_key: "advisory:CVE-2025-55182",
    canonical_id: "CVE-2025-55182",
    cve_ids: ["CVE-2025-55182"],
    ghsa_ids: ["GHSA-demo-55182"],
    osv_ids: ["OSV-2025-55182"],
    sources: [
      {
        source: "nvd",
        advisory_id: "CVE-2025-55182",
        published_at: "2025-12-03T18:00:00Z",
        modified_at: "2025-12-05T09:15:00Z",
        severity_label: "CRITICAL",
        cvss_score: 9.8,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
        cwes: ["CWE-502"],
      },
      {
        source: "ghsa",
        advisory_id: "GHSA-demo-55182",
        published_at: "2025-12-03T18:10:00Z",
        modified_at: "2025-12-05T10:00:00Z",
        severity_label: "CRITICAL",
        cvss_score: 10.0,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H",
        cwes: ["CWE-502", "CWE-94"],
      },
    ],
    source_disagreements: [
      {
        field: "cvss_score",
        values: [
          { source: "nvd", value: "9.8" },
          { source: "ghsa", value: "10.0" },
        ],
      },
    ],
    affected_packages: [
      {
        source: "ghsa",
        ecosystem: "npm",
        package_id: "pkg:npm/react-server-dom",
        purl: "pkg:npm/react-server-dom",
        affected_range: ">= 19.0.0, < 19.0.1",
        fixed_versions: ["19.0.1", "19.1.2"],
      },
    ],
    affected_products: [
      {
        source: "nvd",
        criteria: "cpe:2.3:a:meta:react_server_dom:*:*:*:*:*:node.js:*:*",
        vulnerable: true,
        version_start_including: "19.0.0",
        version_end_excluding: "19.0.1",
      },
    ],
    epss: [
      { source: "epss", probability: "0.94200", percentile: "0.99810", score_date: "2026-01-14" },
    ],
    kev: [
      {
        source: "cisa_kev",
        date_added: "2025-12-05",
        due_date: "2025-12-26",
        required_action:
          "Apply mitigations per vendor instructions or discontinue use of the product.",
        known_ransomware_campaign_use: "Known",
      },
    ],
    references: [
      { source: "nvd", url: "https://nvd.nist.gov/vuln/detail/CVE-2025-55182" },
      { source: "ghsa", url: "https://github.com/advisories/GHSA-demo-55182" },
    ],
    evidence_fact_ids: ["fact:adv:nvd:55182", "fact:adv:ghsa:55182", "fact:adv:kev:55182"],
    latest_observed_at: "2026-01-15T12:00:00Z",
    source_freshness: "active",
    source_confidence: "high",
  },
  "CVE-2024-0001": {
    advisory_key: "advisory:CVE-2024-0001",
    canonical_id: "CVE-2024-0001",
    cve_ids: ["CVE-2024-0001"],
    ghsa_ids: ["GHSA-demo-0001"],
    osv_ids: ["OSV-2024-0001"],
    sources: [
      {
        source: "nvd",
        advisory_id: "CVE-2024-0001",
        published_at: "2024-04-10T10:00:00Z",
        modified_at: "2024-04-12T15:30:00Z",
        severity_label: "HIGH",
        cvss_score: 8.1,
        cvss_vector: "CVSS:3.1/AV:N/AC:H/PR:N/UI:N/S:U/C:H/I:H/A:H",
        cwes: ["CWE-20"],
      },
    ],
    affected_packages: [
      {
        source: "osv",
        ecosystem: "npm",
        package_id: "pkg:npm/undici",
        purl: "pkg:npm/undici",
        affected_range: "< 6.19.8",
        fixed_versions: ["6.19.8"],
      },
    ],
    affected_products: [
      {
        source: "nvd",
        criteria: "cpe:2.3:a:nodejs:undici:*:*:*:*:*:node.js:*:*",
        vulnerable: true,
        version_end_excluding: "6.19.8",
      },
    ],
    epss: [
      { source: "epss", probability: "0.21400", percentile: "0.84200", score_date: "2026-01-14" },
    ],
    kev: [],
    references: [{ source: "nvd", url: "https://nvd.nist.gov/vuln/detail/CVE-2024-0001" }],
    evidence_fact_ids: ["fact:adv:nvd:2024-0001", "fact:adv:osv:2024-0001"],
    latest_observed_at: "2026-01-15T11:30:00Z",
    source_freshness: "active",
    source_confidence: "high",
  },
  "CVE-2025-24813": {
    advisory_key: "advisory:CVE-2025-24813",
    canonical_id: "CVE-2025-24813",
    cve_ids: ["CVE-2025-24813"],
    ghsa_ids: ["GHSA-demo-24813"],
    osv_ids: ["OSV-2025-24813"],
    sources: [
      {
        source: "nvd",
        advisory_id: "CVE-2025-24813",
        published_at: "2025-03-10T12:00:00Z",
        modified_at: "2025-03-12T12:00:00Z",
        severity_label: "HIGH",
        cvss_score: 8.8,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H",
        cwes: ["CWE-502"],
      },
    ],
    affected_packages: [
      {
        source: "osv",
        ecosystem: "maven",
        package_id: "pkg:maven/org.apache.tomcat.embed/tomcat-embed-core",
        affected_range: ">= 10.1.0, < 10.1.35",
        fixed_versions: ["10.1.35"],
      },
    ],
    affected_products: [],
    epss: [
      { source: "epss", probability: "0.61000", percentile: "0.97100", score_date: "2026-01-14" },
    ],
    kev: [],
    references: [{ source: "nvd", url: "https://nvd.nist.gov/vuln/detail/CVE-2025-24813" }],
    evidence_fact_ids: ["fact:adv:nvd:24813"],
    latest_observed_at: "2026-01-15T11:00:00Z",
    source_freshness: "active",
    source_confidence: "high",
  },
  "GHSA-demo-0002": {
    advisory_key: "advisory:GHSA-demo-0002",
    canonical_id: "GHSA-demo-0002",
    cve_ids: [],
    ghsa_ids: ["GHSA-demo-0002"],
    osv_ids: ["GHSA-demo-0002"],
    sources: [
      {
        source: "ghsa",
        advisory_id: "GHSA-demo-0002",
        published_at: "2025-01-10T09:00:00Z",
        modified_at: "2025-01-11T09:00:00Z",
        severity_label: "HIGH",
        cvss_score: 7.5,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H",
        cwes: ["CWE-1321"],
      },
    ],
    affected_packages: [
      {
        source: "ghsa",
        ecosystem: "npm",
        package_id: "pkg:npm/xlsx",
        affected_range: "< 0.20.2",
        fixed_versions: ["0.20.2"],
      },
    ],
    affected_products: [],
    epss: [],
    kev: [],
    references: [{ source: "ghsa", url: "https://github.com/advisories/GHSA-demo-0002" }],
    evidence_fact_ids: ["fact:adv:ghsa:0002"],
    latest_observed_at: "2026-01-15T10:00:00Z",
    source_freshness: "active",
    source_confidence: "high",
  },
};

export const DEMO_ADVISORY_FINDINGS: readonly DemoImpactRow[] = [
  {
    finding_id: "imp-demo-1",
    cve_id: "CVE-2025-55182",
    advisory_id: "GHSA-demo-55182",
    repository_id: "repository:checkout-service",
    repository_name: "acme/checkout-service",
    service_ids: ["checkout-service"],
    workload_ids: ["workload:checkout-service"],
    package_id: "pkg:npm/react-server-dom",
    package_name: "react-server-dom",
    ecosystem: "npm",
    observed_version: "19.0.0",
    fixed_version: "19.0.1",
    impact_status: "affected_exact",
    priority_bucket: "P0",
    priority_score: 98,
    known_exploited: true,
    runtime_reachability: "deployed_active",
    environments: ["prod-us-east-1"],
  },
  {
    finding_id: "imp-demo-2",
    cve_id: "CVE-2025-55182",
    advisory_id: "GHSA-demo-55182",
    repository_id: "repository:payments-api",
    repository_name: "acme/payments-api",
    service_ids: ["payments-api"],
    workload_ids: ["workload:payments-api"],
    package_id: "pkg:npm/react-server-dom",
    package_name: "react-server-dom",
    ecosystem: "npm",
    observed_version: "19.0.1",
    fixed_version: "19.0.1",
    impact_status: "not_affected_known_fixed",
    priority_bucket: "P4",
    priority_score: 10,
    known_exploited: true,
    runtime_reachability: "not_reachable",
    environments: ["prod-us-east-1"],
  },
  {
    finding_id: "imp-demo-3",
    cve_id: "CVE-2024-0001",
    advisory_id: "GHSA-demo-0001",
    repository_id: "repository:checkout-service",
    repository_name: "acme/checkout-service",
    service_ids: ["checkout-service"],
    workload_ids: ["workload:checkout-service"],
    package_id: "pkg:npm/undici",
    package_name: "undici",
    ecosystem: "npm",
    observed_version: "6.19.2",
    fixed_version: "6.19.8",
    impact_status: "affected_exact",
    priority_bucket: "P1",
    priority_score: 82,
    known_exploited: false,
    runtime_reachability: "deployed_active",
    environments: ["prod-us-east-1"],
  },
  {
    finding_id: "imp-demo-4",
    cve_id: "CVE-2025-24813",
    advisory_id: "GHSA-demo-24813",
    repository_id: "repository:ledger-service",
    repository_name: "acme/ledger-service",
    service_ids: ["ledger-service"],
    workload_ids: ["workload:ledger-service"],
    package_id: "pkg:maven/org.apache.tomcat.embed/tomcat-embed-core",
    package_name: "tomcat-embed-core",
    ecosystem: "maven",
    observed_version: "10.1.30",
    fixed_version: "10.1.35",
    impact_status: "affected_exact",
    priority_bucket: "P1",
    priority_score: 86,
    known_exploited: false,
    runtime_reachability: "deployed_active",
    environments: ["prod-us-east-1"],
  },
];

export function demoVulnerabilityDetail(id: string): Record<string, unknown> | null {
  const trimmed = id.trim();
  if (!trimmed) return null;
  const upper = trimmed.toUpperCase();
  if (DEMO_ADVISORIES[upper]) return DEMO_ADVISORIES[upper];
  if (DEMO_ADVISORIES[trimmed]) return DEMO_ADVISORIES[trimmed];
  for (const row of Object.values(DEMO_ADVISORIES)) {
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

export function demoImpactFindingsForAdvisory(params: URLSearchParams): Record<string, unknown> {
  const cveId = (params.get("cve_id") ?? "").trim().toUpperCase();
  const advisoryId = (params.get("advisory_id") ?? "").trim().toUpperCase();
  const packageId = (params.get("package_id") ?? "").trim().toLowerCase();
  const detailMode = (params.get("detail") ?? "").trim();
  const afterId = (params.get("after_finding_id") ?? "").trim();
  const rawLimit = Number(params.get("limit"));
  const limit = Number.isFinite(rawLimit) && rawLimit > 0 ? Math.min(rawLimit, 200) : 25;

  const filtered = DEMO_ADVISORY_FINDINGS.filter((row) => {
    const matchesId =
      (cveId !== "" && row.cve_id.toUpperCase() === cveId) ||
      (advisoryId !== "" &&
        (row.advisory_id.toUpperCase() === advisoryId || row.cve_id.toUpperCase() === advisoryId));
    if (!matchesId) return false;
    if (
      packageId !== "" &&
      row.package_id.toLowerCase() !== packageId &&
      row.package_name.toLowerCase() !== packageId
    ) {
      return false;
    }
    return afterId === "" || row.finding_id > afterId;
  });

  const page = filtered.slice(0, limit);
  const truncated = filtered.length > limit;
  const last = page[page.length - 1];
  const projected = page.map((row) => {
    if (detailMode === "handles") {
      const { service_ids: _s, workload_ids: _w, environments: _e, ...handle } = row;
      void _s;
      void _w;
      void _e;
      return handle;
    }
    return row;
  });
  return {
    findings: projected,
    count: projected.length,
    limit,
    truncated,
    ...(truncated && last ? { next_cursor: { after_finding_id: last.finding_id } } : {}),
  };
}
