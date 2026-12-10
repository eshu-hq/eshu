// api/demoSecurityCommandFixtures.ts
// Synthetic, neutral demo fixtures for the unified /security Command Console.

export const demoSecurityFindingsSummary = {
  total: 12,
  by_severity: { CRITICAL: 2, HIGH: 4, MEDIUM: 4, LOW: 2 },
  by_source_tool: { guardduty: 3, inspector2: 6, securityhub: 3 },
  by_account: [
    {
      account_id: "111111111111",
      account_name: "demo-prod",
      total: 8,
      critical: 2,
      high: 3,
      medium: 2,
      low: 1,
      inspector_count: 4,
      guardduty_count: 2,
      securityhub_count: 2,
      collector_cap_reached: false,
    },
    {
      account_id: "222222222222",
      account_name: "demo-stage",
      total: 4,
      critical: 0,
      high: 1,
      medium: 2,
      low: 1,
      inspector_count: 2,
      guardduty_count: 1,
      securityhub_count: 1,
      collector_cap_reached: false,
    },
  ],
  by_finding_type: [
    { finding_type: "Recon:EC2/PortProbeUnprotectedPort", count: 2, critical: 1, high: 1 },
    { finding_type: "PACKAGE_VULNERABILITY", count: 6, critical: 1, high: 2 },
    { finding_type: "RDS.2", count: 1, critical: 0, high: 1 },
  ],
  delegated_admin_duplicates_hidden: 1,
};

export const demoSecurityFindings = {
  total: 3,
  count: 3,
  deduplicated_count: 1,
  findings: [
    {
      uid: "finding:gd-demo-1",
      finding_id: "gd-demo-1",
      dedup_key: "gd:demo:portprobe:1",
      source_tool: "guardduty",
      finding_type: "Recon:EC2/PortProbeUnprotectedPort",
      title: "Unprotected port probed on checkout-edge-01",
      description: "Synthetic GuardDuty demo finding for console verification.",
      severity: "CRITICAL",
      severity_rank: 4,
      status: "ACTIVE",
      account_id: "111111111111",
      account_name: "demo-prod",
      region: "us-east-1",
      event_count: 42,
      last_seen: "2026-01-15T12:00:00Z",
      affected_resources: [
        {
          uid: "aws:ec2:i-demo0001",
          resource_id: "i-demo0001",
          resource_type: "aws_ec2_instance",
          name: "checkout-edge-01",
          account_id: "111111111111",
          account_name: "demo-prod",
        },
      ],
    },
    {
      uid: "finding:insp-demo-2",
      finding_id: "insp-demo-2",
      dedup_key: "insp:demo:cve-2024-0001",
      source_tool: "inspector2",
      finding_type: "PACKAGE_VULNERABILITY",
      title: "CVE-2024-0001 in checkout-service container image",
      severity: "HIGH",
      severity_rank: 3,
      status: "ACTIVE",
      account_id: "111111111111",
      account_name: "demo-prod",
      region: "us-east-1",
      cve_id: "CVE-2024-0001",
      last_seen: "2026-01-15T11:30:00Z",
      affected_resources: [
        {
          uid: "aws:ec2:i-demo0001",
          resource_id: "i-demo0001",
          resource_type: "aws_ec2_instance",
          name: "checkout-edge-01",
        },
      ],
    },
  ],
};

export const demoToxicCombinations = {
  combinations: [
    {
      host: {
        uid: "aws:ec2:i-demo0001",
        resource_id: "i-demo0001",
        name: "checkout-edge-01",
        instance_profile: "checkout-edge-role",
        account_id: "111111111111",
        account_name: "demo-prod",
        region: "us-east-1",
      },
      risk_score: 92,
      severity: "CRITICAL",
      rule_id: "internet-exposed-admin-host",
      rule_title: "Internet-exposed host with active GuardDuty finding",
      risk_factors: ["public_ip", "open_sg_ingress", "active_guardduty"],
      owning_repo_id: "repository:checkout-service",
      owning_repo_slug: "acme/checkout-service",
    },
  ],
};

export const demoHostBlastRadius = {
  host: {
    uid: "aws:ec2:i-demo0001",
    resource_id: "i-demo0001",
    name: "checkout-edge-01",
    account_id: "111111111111",
    account_name: "demo-prod",
    region: "us-east-1",
    public_ip: "203.0.113.10",
  },
  iam_blast_radius: {
    roles: ["checkout-edge-role"],
    policies: ["CheckoutReadSecrets"],
    escalations: [],
  },
  network_exposure: {
    public_exposure: true,
    security_groups: [
      { uid: "sg-demo-01", name: "checkout-edge-sg", risky_rules: ["0.0.0.0/0:22"] },
    ],
  },
  lateral_movement: {
    reachable_targets: [
      {
        uid: "aws:rds:checkout-db",
        name: "checkout-db",
        resource_type: "aws_rds_instance",
        path_reason: "SG tcp:5432",
      },
    ],
  },
  data_and_secrets: {
    secrets: ["prod/checkout/signing-key"],
    datastores: ["checkout-db"],
  },
  code_and_iac: {
    owning_repo: { repo_id: "repository:checkout-service", repo_slug: "acme/checkout-service" },
    effective_owner: "@acme/checkout-team",
    terraform_state_address: "aws_instance.checkout_edge",
    terraform_hcl_handles: [{ file_path: "infra/main.tf", line_start: 14, line_end: 42 }],
    deployment_pipelines: ["deploy-checkout-prod"],
  },
  forensic_log_locations: { sinks: ["s3://demo-audit-logs/cloudtrail"] },
  active_findings: {
    count: 1,
    items: [
      {
        finding_id: "gd-demo-1",
        source_tool: "guardduty",
        severity: "CRITICAL",
        title: "Unprotected port probed",
      },
    ],
  },
};

export const demoRemediationActions = {
  actions: [
    {
      rank: 1,
      action_id: "act-demo-1",
      title: "Restrict SSH ingress on checkout-edge-sg",
      category: "network",
      severity: "CRITICAL",
      affected_resources: 1,
      finding_count: 2,
      account_id: "111111111111",
      account_name: "demo-prod",
      repo_id: "repository:checkout-service",
      repo_slug: "acme/checkout-service",
      effective_owner: "@acme/checkout-team",
    },
  ],
};

export const demoDependabotReconciliations = {
  total: 2,
  by_provider_state: { open: 2 },
  by_reconciliation_status: { matched: 1, unmatched: 1 },
  reconciliations: [
    {
      reconciliation_id: "rec-demo-1",
      repository_id: "repository:checkout-service",
      repository_slug: "acme/checkout-service",
      package_id: "pkg:npm/undici",
      package_name: "undici",
      severity: "HIGH",
      provider: "github_dependabot",
      provider_state: "open",
      reconciliation_status: "matched",
      cve_ids: ["CVE-2024-0001"],
      ghsa_ids: ["GHSA-demo-0001"],
      manifest_path: "package-lock.json",
    },
    {
      reconciliation_id: "rec-demo-2",
      repository_id: "repository:checkout-service",
      repository_slug: "acme/checkout-service",
      package_id: "pkg:npm/xlsx",
      package_name: "xlsx",
      severity: "HIGH",
      provider: "github_dependabot",
      provider_state: "open",
      reconciliation_status: "unmatched",
      cve_ids: [],
      ghsa_ids: ["GHSA-demo-0002"],
      manifest_path: "package-lock.json",
    },
  ],
};

export const demoSecurityPosture = {
  correlation_coverage: {
    oci_labeled_pct: 100.0,
    dependabot_matched_pct: 50.0,
    iac_owned_pct: 90.0,
    sbom_coverage_pct: 60.0,
    k8s_workload_linked_pct: 75.0,
    observed_counts: {
      container_images_exact_digest: 100,
      container_images_total: 100,
      security_alerts_matched: 1,
      security_alerts_total: 2,
      cloud_resources_iac_owned: 18,
      cloud_resources_total: 20,
      sbom_attached: 60,
      k8s_workloads_linked: 15,
      k8s_workloads_total: 20,
    },
  },
  collector_readiness: { live: 5, degraded: 0, disabled: 0 },
};

export const demoCollectorsStatus = {
  collectors: [
    {
      instance_id: "aws-cloud-demo",
      collector_kind: "aws",
      display_name: "AWS Cloud",
      health: "observed",
      observation_count: 1420,
      last_observed_at: "2026-01-15T12:00:00Z",
    },
  ],
};

export const demoOperatorControlPlane = {
  queue: { outstanding: 0, retrying: 0, dead_letter: 0 },
  reducer_domains: [],
  dead_letters: { by_domain: [] },
};

export const demoRuntimeDeclarations = {
  count: 4,
  truncated: false,
  declarations: [
    {
      repo_id: "repository:acme-checkout",
      repo_name: "acme/checkout-service",
      relative_path: "iac/.terraform-version",
      line_number: 1,
      runtime: "terraform",
      source_kind: "terraform_version",
      raw_spec: "1.14.6",
      spec_kind: "exact",
      eol_risk: {
        status: "eol",
        cycle: "1.14",
        eol_date: "2026-08-26",
        product: "terraform",
        reason: "terraform 1.14 reached end-of-life on 2026-08-26",
      },
    },
    {
      repo_id: "repository:acme-infra",
      repo_name: "acme/infra-terraform",
      relative_path: "modules/vpc/versions.tf",
      line_number: 2,
      runtime: "terraform",
      source_kind: "terraform_required_version",
      raw_spec: ">= 1.0",
      spec_kind: "range",
    },
    {
      repo_id: "repository:acme-checkout",
      repo_name: "acme/checkout-service",
      relative_path: ".nvmrc",
      line_number: 1,
      runtime: "node",
      source_kind: "nvmrc",
      raw_spec: "22.12.0",
      spec_kind: "exact",
      eol_risk: {
        status: "support-ending",
        cycle: "22",
        support_date: "2025-10-21",
        eol_date: "2027-04-30",
        product: "nodejs",
        reason: "nodejs 22 active support ended 2025-10-21; security-only until 2027-04-30",
      },
    },
    {
      repo_id: "repository:acme-api",
      repo_name: "acme/payments-api",
      relative_path: "go.mod",
      line_number: 3,
      runtime: "go",
      source_kind: "go_mod_go",
      raw_spec: "1.26",
      spec_kind: "partial",
      eol_risk: {
        status: "supported",
        cycle: "1.26",
        product: "go",
        reason: "go 1.26 is actively maintained",
      },
    },
  ],
};

export const demoHardcodedSecrets = {
  findings: [
    {
      id: "sec-demo-1",
      severity: "HIGH",
      detector: "aws-access-key",
      repository_id: "repository:acme-checkout",
      repository_slug: "acme/checkout-service",
      file_path: "deploy/legacy/env.example.sh",
      line_number: 18,
      snippet: "export AWS_SECRET_ACCESS_KEY=***REDACTED***",
    },
  ],
};

export const demoSupplyChainEcosystemInventory = {
  buckets: [
    { key: "npm", label: "npm", count: 14 },
    { key: "go", label: "go", count: 6 },
    { key: "pypi", label: "pypi", count: 4 },
  ],
};

export const demoSupplyChainCveInventory = {
  buckets: [
    {
      key: "CVE-2025-55182",
      severity: "CRITICAL",
      kev: true,
      package_name: "react-server-dom",
      ecosystem: "npm",
      count: 4,
    },
    {
      key: "CVE-2025-24813",
      severity: "HIGH",
      kev: false,
      package_name: "tomcat-embed-core",
      ecosystem: "maven",
      count: 2,
    },
  ],
};

export const demoSupplyChainKevFindings = {
  findings: [
    {
      finding_id: "imp-demo-1",
      cve_id: "CVE-2025-55182",
      severity: "CRITICAL",
      package_name: "react-server-dom",
      ecosystem: "npm",
      repository_id: "repository:acme-checkout",
      repository_name: "acme/checkout-service",
      observed_version: "19.0.0",
      impact_status: "vulnerable",
      priority_bucket: "P0",
    },
  ],
};

export const demoCveCorrelation = {
  cve_id: "CVE-2025-55182",
  severity: "CRITICAL",
  kev: true,
  vulnerability: {
    canonical_id: "CVE-2025-55182",
    severity: "CRITICAL",
    kev: true,
    cvss_score: 9.8,
  },
  code_impact: [
    { repository_id: "repository:acme-checkout", repository_name: "acme/checkout-service" },
  ],
  security_alerts: [{ id: "dependabot-1", package_name: "react-server-dom" }],
  containers_and_sboms: {
    container_images: [],
    sbom_attachments: [],
  },
  cloud_runtime: [{ uid: "finding:demo:cve-1", title: "Inspector2 finding on checkout-edge-01" }],
  blast_radius: [{ host_uid: "i-demo0001", name: "checkout-edge-01" }],
};
