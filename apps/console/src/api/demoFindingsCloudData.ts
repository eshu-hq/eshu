// api/demoFindingsCloudData.ts
// Synthetic wire-faithful cloud security findings dataset for
// GET /api/v0/security/findings and GET /api/v0/security/findings/summary (#12791).

export interface DemoCloudFindingWireRow {
  readonly account_id: string;
  readonly account_name: string;
  readonly action_summary?: {
    readonly blocked?: boolean;
    readonly direction?: string;
    readonly domain?: string;
    readonly operation?: string;
    readonly protocol?: string;
    readonly remote_port?: number;
    readonly service_name?: string;
  };
  readonly action_type?: string;
  readonly actor_summary?: {
    readonly access_key_id?: string;
    readonly principal_arn?: string;
    readonly principal_type?: string;
    readonly remote_asn?: string;
    readonly remote_country?: string;
    readonly remote_ip?: string;
    readonly user_agent?: string;
  };
  readonly affected_resources: readonly {
    readonly resource_arn?: string;
    readonly resource_id: string;
    readonly resource_type: string;
    readonly resource_uid: string;
  }[];
  readonly category: string;
  readonly console_url?: string;
  readonly cve_id?: string;
  readonly dedup_key: string;
  readonly delegated_admin_duplicate?: boolean;
  readonly detector_id?: string;
  readonly event_count?: number;
  readonly exploit_available?: boolean;
  readonly finding_arn?: string;
  readonly finding_id: string;
  readonly finding_type: string;
  readonly first_seen_at: string;
  readonly fix_available?: boolean;
  readonly last_seen_at: string;
  readonly product_name: string;
  readonly provider: string;
  readonly record_state: string;
  readonly region: string;
  readonly severity_label: "CRITICAL" | "HIGH" | "MEDIUM" | "LOW" | "INFORMATIONAL";
  readonly severity_rank: number;
  readonly severity_score: number;
  readonly source_service: string;
  readonly source_services: readonly string[];
  readonly title: string;
  readonly uid: string;
  readonly workflow_status: string;
}

export const demoCloudFindingRows: readonly DemoCloudFindingWireRow[] = [
  {
    uid: "finding:gd-demo-1",
    provider: "aws",
    source_service: "guardduty",
    source_services: ["guardduty", "securityhub"],
    account_id: "111111111111",
    account_name: "demo-prod",
    region: "us-east-1",
    finding_id: "gd-demo-1",
    dedup_key: "gd:demo:portprobe:1",
    finding_type: "Recon:EC2/PortProbeUnprotectedPort",
    severity_label: "CRITICAL",
    severity_rank: 4,
    severity_score: 9.1,
    record_state: "ACTIVE",
    workflow_status: "NEW",
    product_name: "GuardDuty",
    category: "network_exposure",
    title: "Unprotected port probed on checkout-edge-01",
    first_seen_at: "2026-01-14T09:00:00Z",
    last_seen_at: "2026-01-15T12:00:00Z",
    event_count: 42,
    action_type: "PORT_PROBE",
    action_summary: {
      direction: "INBOUND",
      protocol: "TCP",
      remote_port: 8443,
      blocked: false,
    },
    actor_summary: {
      remote_ip: "198.51.100.42",
      remote_asn: "AS64512",
      remote_country: "US",
    },
    affected_resources: [
      {
        resource_uid: "aws:ec2:i-demo0001",
        resource_id: "i-demo0001",
        resource_type: "aws_ec2_instance",
        resource_arn: "arn:aws:ec2:us-east-1:111111111111:instance/i-demo0001",
      },
    ],
    exploit_available: true,
    fix_available: true,
    console_url: "https://console.aws.amazon.com/guardduty/home?region=us-east-1",
  },
  {
    uid: "finding:insp-demo-2",
    provider: "aws",
    source_service: "inspector2",
    source_services: ["inspector2"],
    account_id: "111111111111",
    account_name: "demo-prod",
    region: "us-east-1",
    finding_id: "insp-demo-2",
    dedup_key: "insp:demo:cve-2024-0001",
    finding_type: "PACKAGE_VULNERABILITY",
    severity_label: "HIGH",
    severity_rank: 3,
    severity_score: 8.2,
    record_state: "ACTIVE",
    workflow_status: "NOTIFIED",
    product_name: "Inspector",
    category: "vulnerability",
    title: "CVE-2024-0001 in checkout-service container image",
    cve_id: "CVE-2024-0001",
    first_seen_at: "2026-01-12T08:00:00Z",
    last_seen_at: "2026-01-15T11:30:00Z",
    event_count: 3,
    affected_resources: [
      {
        resource_uid: "aws:ecr:checkout-service",
        resource_id: "checkout-service:1.4.2",
        resource_type: "aws_ecr_container_image",
        resource_arn: "arn:aws:ecr:us-east-1:111111111111:repository/checkout-service",
      },
    ],
    exploit_available: true,
    fix_available: true,
  },
  {
    uid: "finding:sh-demo-3",
    provider: "aws",
    source_service: "securityhub",
    source_services: ["securityhub"],
    account_id: "222222222222",
    account_name: "demo-stage",
    region: "us-west-2",
    finding_id: "sh-demo-3",
    dedup_key: "sh:demo:rds-2",
    finding_type: "Software and Configuration Checks/Industry and Regulatory Standards/RDS.2",
    severity_label: "MEDIUM",
    severity_rank: 2,
    severity_score: 5.5,
    record_state: "ACTIVE",
    workflow_status: "NEW",
    product_name: "Security Hub",
    category: "configuration",
    title: "RDS DB instance should prohibit public access",
    first_seen_at: "2026-01-10T10:00:00Z",
    last_seen_at: "2026-01-15T09:15:00Z",
    event_count: 1,
    affected_resources: [
      {
        resource_uid: "aws:rds:payments-stage",
        resource_id: "payments-stage",
        resource_type: "aws_rds_instance",
        resource_arn: "arn:aws:rds:us-west-2:222222222222:db:payments-stage",
      },
    ],
    exploit_available: false,
    fix_available: true,
  },
  {
    uid: "finding:insp-demo-4",
    provider: "aws",
    source_service: "inspector2",
    source_services: ["inspector2"],
    account_id: "222222222222",
    account_name: "demo-stage",
    region: "us-west-2",
    finding_id: "insp-demo-4",
    dedup_key: "insp:demo:cve-2025-55182",
    finding_type: "PACKAGE_VULNERABILITY",
    severity_label: "LOW",
    severity_rank: 1,
    severity_score: 3.4,
    record_state: "ARCHIVED",
    workflow_status: "RESOLVED",
    product_name: "Inspector",
    category: "vulnerability",
    title: "CVE-2025-55182 resolved on staging worker image",
    cve_id: "CVE-2025-55182",
    first_seen_at: "2026-01-05T12:00:00Z",
    last_seen_at: "2026-01-13T16:40:00Z",
    event_count: 1,
    affected_resources: [
      {
        resource_uid: "aws:ecr:payments-api",
        resource_id: "payments-api:2.0.1",
        resource_type: "aws_ecr_container_image",
        resource_arn: "arn:aws:ecr:us-west-2:222222222222:repository/payments-api",
      },
    ],
    exploit_available: false,
    fix_available: true,
  },
];
