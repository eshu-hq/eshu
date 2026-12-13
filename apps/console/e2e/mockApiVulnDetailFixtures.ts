// mockApiVulnDetailFixtures.ts — Wire-faithful Go fixture corpus for the
// 3-tab Vulnerability Detail Workbench E2E routes:
//   - GET /api/v0/supply-chain/vulnerabilities/{id}
//   - GET /api/v0/supply-chain/impact/findings?cve_id=... | advisory_id=...
//   - GET /api/v0/investigations/supply-chain/impact/packet
//   - GET /api/v0/security/cve/{cve_id}/correlation

export interface MockVulnImpactRow {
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
  readonly image_ref?: string;
  readonly subject_digest?: string;
}

export const MOCK_VULN_ADVISORIES: Readonly<Record<string, Record<string, unknown>>> = {
  "CVE-2024-0001": {
    advisory_key: "advisory:CVE-2024-0001",
    canonical_id: "CVE-2024-0001",
    cve_ids: ["CVE-2024-0001"],
    ghsa_ids: ["GHSA-0001-aaaa-bbbb"],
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
        cwes: ["CWE-20", "CWE-78"],
      },
      {
        source: "ghsa",
        advisory_id: "GHSA-0001-aaaa-bbbb",
        published_at: "2024-04-10T11:00:00Z",
        modified_at: "2024-04-13T08:00:00Z",
        severity_label: "CRITICAL",
        cvss_score: 9.1,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:N",
        cwes: ["CWE-20"],
      },
    ],
    source_disagreements: [
      {
        field: "severity_label",
        values: [
          { source: "nvd", value: "HIGH" },
          { source: "ghsa", value: "CRITICAL" },
        ],
      },
    ],
    affected_packages: [
      {
        source: "ghsa",
        ecosystem: "npm",
        package_id: "sample-lib",
        purl: "pkg:npm/sample-lib",
        affected_range: ">= 1.0.0, < 2.0.1",
        fixed_versions: ["2.0.1", "2.1.0"],
      },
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
        criteria: "cpe:2.3:a:sample:sample_lib:*:*:*:*:*:node.js:*:*",
        vulnerable: true,
        version_start_including: "1.0.0",
        version_end_excluding: "2.0.1",
      },
    ],
    epss: [
      { source: "epss", probability: "0.42100", percentile: "0.94100", score_date: "2026-01-14" },
    ],
    kev: [
      {
        source: "cisa_kev",
        date_added: "2024-04-15",
        due_date: "2024-05-06",
        required_action: "Upgrade sample-lib to 2.0.1 or newer per vendor advisory.",
        known_ransomware_campaign_use: "Known",
      },
    ],
    references: [
      { source: "nvd", url: "https://nvd.nist.gov/vuln/detail/CVE-2024-0001" },
      { source: "ghsa", url: "https://github.com/advisories/GHSA-0001-aaaa-bbbb" },
    ],
    evidence_fact_ids: ["fact:adv:nvd:cve-2024-0001", "fact:adv:ghsa:0001", "fact:adv:kev:0001"],
    latest_observed_at: "2026-01-15T12:00:00Z",
    source_freshness: "active",
    source_confidence: "high",
  },
  "GHSA-xxxx-xxxx-xxxx": {
    advisory_key: "advisory:GHSA-xxxx-xxxx-xxxx",
    canonical_id: "GHSA-xxxx-xxxx-xxxx",
    cve_ids: ["CVE-2024-5555"],
    ghsa_ids: ["GHSA-xxxx-xxxx-xxxx"],
    osv_ids: ["GHSA-xxxx-xxxx-xxxx"],
    sources: [
      {
        source: "ghsa",
        advisory_id: "GHSA-xxxx-xxxx-xxxx",
        published_at: "2024-09-10T10:00:00Z",
        modified_at: "2024-09-12T12:00:00Z",
        severity_label: "HIGH",
        cvss_score: 7.5,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:H/A:N",
        cwes: ["CWE-601"],
      },
    ],
    affected_packages: [
      {
        source: "ghsa",
        ecosystem: "npm",
        package_id: "express",
        purl: "pkg:npm/express",
        affected_range: "< 4.21.1",
        fixed_versions: ["4.21.1"],
      },
    ],
    affected_products: [
      {
        source: "nvd",
        criteria: "cpe:2.3:a:expressjs:express:*:*:*:*:*:node.js:*:*",
        vulnerable: true,
        version_end_excluding: "4.21.1",
      },
    ],
    epss: [
      { source: "epss", probability: "0.08500", percentile: "0.78000", score_date: "2026-01-14" },
    ],
    kev: [],
    references: [{ source: "ghsa", url: "https://github.com/advisories/GHSA-xxxx-xxxx-xxxx" }],
    evidence_fact_ids: ["fact:adv:ghsa:xxxx"],
    latest_observed_at: "2026-01-15T11:45:00Z",
    source_freshness: "active",
    source_confidence: "high",
  },
  "CVE-2024-medium": {
    advisory_key: "advisory:CVE-2024-medium",
    canonical_id: "CVE-2024-medium",
    cve_ids: ["CVE-2024-4444"],
    ghsa_ids: ["GHSA-med-4444"],
    osv_ids: ["OSV-2024-4444"],
    sources: [
      {
        source: "nvd",
        advisory_id: "CVE-2024-4444",
        published_at: "2024-05-01T08:00:00Z",
        modified_at: "2024-05-05T08:00:00Z",
        severity_label: "MEDIUM",
        cvss_score: 5.3,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:L/I:N/A:N",
        cwes: ["CWE-200"],
      },
    ],
    affected_packages: [
      {
        source: "osv",
        ecosystem: "npm",
        package_id: "medium-pkg",
        affected_range: "< 3.2.0",
        fixed_versions: ["3.2.0"],
      },
    ],
    affected_products: [
      {
        source: "nvd",
        criteria: "cpe:2.3:a:sample:medium_pkg:*:*:*:*:*:node.js:*:*",
        vulnerable: true,
        version_end_excluding: "3.2.0",
      },
    ],
    epss: [
      { source: "epss", probability: "0.01200", percentile: "0.45000", score_date: "2026-01-14" },
    ],
    kev: [],
    references: [{ source: "nvd", url: "https://nvd.nist.gov/vuln/detail/CVE-2024-4444" }],
    evidence_fact_ids: ["fact:adv:nvd:4444"],
    latest_observed_at: "2026-01-15T10:00:00Z",
    source_freshness: "active",
    source_confidence: "medium",
    truncated: true,
    affected_product_count: 64,
    affected_products_truncated: true,
  },
  "GHSA-yyyy": {
    advisory_key: "advisory:GHSA-yyyy",
    canonical_id: "GHSA-yyyy",
    cve_ids: [],
    ghsa_ids: ["GHSA-yyyy"],
    osv_ids: ["GHSA-yyyy"],
    sources: [
      {
        source: "ghsa",
        advisory_id: "GHSA-yyyy",
        published_at: "2024-06-01T09:00:00Z",
        modified_at: "2024-06-03T09:00:00Z",
        severity_label: "MEDIUM",
        cvss_score: 5.3,
        cvss_vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:U/C:L/I:L/A:N",
        cwes: ["CWE-918"],
      },
    ],
    affected_packages: [
      {
        source: "ghsa",
        ecosystem: "npm",
        package_id: "axios",
        affected_range: "< 1.7.0",
        fixed_versions: ["1.7.0"],
      },
    ],
    affected_products: [],
    epss: [],
    kev: [],
    references: [{ source: "ghsa", url: "https://github.com/advisories/GHSA-yyyy" }],
    evidence_fact_ids: ["fact:adv:ghsa:yyyy"],
    latest_observed_at: "2026-01-15T09:00:00Z",
    source_freshness: "active",
    source_confidence: "high",
  },
};

export const MOCK_VULN_IMPACT_FINDINGS: readonly MockVulnImpactRow[] = [
  {
    finding_id: "finding:001",
    cve_id: "CVE-2024-0001",
    advisory_id: "GHSA-0001-aaaa-bbbb",
    repository_id: "repository:checkout-service",
    repository_name: "acme/checkout-service",
    service_ids: ["checkout-service"],
    workload_ids: ["workload:checkout-service"],
    package_id: "sample-lib",
    package_name: "sample-lib",
    ecosystem: "npm",
    observed_version: "1.9.4",
    fixed_version: "2.0.1",
    impact_status: "affected_exact",
    priority_bucket: "P0",
    priority_score: 96,
    known_exploited: true,
    runtime_reachability: "deployed_active",
    environments: ["prod-us-east-1"],
    image_ref: "ghcr.io/acme/checkout-service:1.4.2",
    subject_digest: "sha256:abc1234567890",
  },
  {
    finding_id: "finding:002",
    cve_id: "CVE-2024-0001",
    advisory_id: "GHSA-0001-aaaa-bbbb",
    repository_id: "repository:payments-api",
    repository_name: "acme/payments-api",
    service_ids: ["payments-api"],
    workload_ids: ["workload:payments-api"],
    package_id: "pkg:npm/undici",
    package_name: "pkg:npm/undici",
    ecosystem: "npm",
    observed_version: "6.18.0",
    fixed_version: "6.19.8",
    impact_status: "affected_exact",
    priority_bucket: "P1",
    priority_score: 84,
    known_exploited: true,
    runtime_reachability: "deployed_active",
    environments: ["prod-us-east-1"],
  },
  {
    finding_id: "finding:003",
    cve_id: "CVE-2024-0001",
    advisory_id: "GHSA-0001-aaaa-bbbb",
    repository_id: "repository:ledger-service",
    repository_name: "acme/ledger-service",
    service_ids: ["ledger-service"],
    workload_ids: ["workload:ledger-service"],
    package_id: "sample-lib",
    package_name: "sample-lib",
    ecosystem: "npm",
    observed_version: "2.0.1",
    fixed_version: "2.0.1",
    impact_status: "not_affected_known_fixed",
    priority_bucket: "P4",
    priority_score: 12,
    known_exploited: true,
    runtime_reachability: "not_reachable",
    environments: ["prod-us-east-1"],
  },
  {
    finding_id: "finding:004",
    cve_id: "CVE-2024-5555",
    advisory_id: "GHSA-xxxx-xxxx-xxxx",
    repository_id: "repository:checkout-service",
    repository_name: "acme/checkout-service",
    service_ids: ["checkout-service"],
    workload_ids: ["workload:checkout-service"],
    package_id: "express",
    package_name: "express",
    ecosystem: "npm",
    observed_version: "4.19.2",
    fixed_version: "4.21.1",
    impact_status: "affected_exact",
    priority_bucket: "P1",
    priority_score: 78,
    known_exploited: false,
    runtime_reachability: "deployed_active",
    environments: ["prod-us-east-1"],
  },
  {
    finding_id: "finding:005",
    cve_id: "CVE-2024-MEDIUM",
    advisory_id: "GHSA-med-4444",
    repository_id: "repository:payments-api",
    repository_name: "acme/payments-api",
    service_ids: ["payments-api"],
    workload_ids: ["workload:payments-api"],
    package_id: "medium-pkg",
    package_name: "medium-pkg",
    ecosystem: "npm",
    observed_version: "3.1.0",
    fixed_version: "3.2.0",
    impact_status: "affected_exact",
    priority_bucket: "P2",
    priority_score: 52,
    known_exploited: false,
    runtime_reachability: "unknown",
    environments: ["stage-us-east-1"],
  },
  {
    finding_id: "finding:006",
    cve_id: "",
    advisory_id: "GHSA-yyyy",
    repository_id: "repository:checkout-service",
    repository_name: "acme/checkout-service",
    service_ids: ["checkout-service"],
    workload_ids: ["workload:checkout-service"],
    package_id: "axios",
    package_name: "axios",
    ecosystem: "npm",
    observed_version: "1.6.8",
    fixed_version: "1.7.0",
    impact_status: "affected_derived",
    priority_bucket: "P2",
    priority_score: 48,
    known_exploited: false,
    runtime_reachability: "deployed_active",
    environments: ["prod-us-east-1"],
  },
];
