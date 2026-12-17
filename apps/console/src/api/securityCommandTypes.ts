// api/securityCommandTypes.ts
// Shared TypeScript contracts for the unified /security workspace (Views 1-6).

export type SecurityTabId =
  | "triage"
  | "toxic"
  | "remediation"
  | "supply-chain"
  | "edge"
  | "coverage";

export type SecuritySeverity = "CRITICAL" | "HIGH" | "MEDIUM" | "LOW" | "INFORMATIONAL" | "UNKNOWN";

export interface SecurityAffectedResource {
  readonly uid: string;
  readonly resource_id: string;
  readonly resource_type: string;
  readonly name?: string;
  readonly account_id?: string;
  readonly account_name?: string;
  readonly region?: string;
}

export interface SecurityFindingRow {
  readonly uid: string;
  readonly finding_id: string;
  readonly dedup_key: string;
  readonly source_tool: string;
  readonly finding_type: string;
  readonly title: string;
  readonly description?: string;
  readonly severity: string;
  readonly severity_rank: number;
  readonly status: string;
  readonly account_id: string;
  readonly account_name?: string;
  readonly region?: string;
  readonly event_count?: number;
  readonly first_seen?: string;
  readonly last_seen?: string;
  readonly cve_id?: string;
  readonly package_name?: string;
  readonly exploit_available?: boolean | null;
  readonly fix_available?: boolean | null;
  readonly affected_resources: readonly SecurityAffectedResource[];
  readonly delegated_admin_duplicates?: number;
}

export interface SecurityFindingsListResponse {
  readonly findings: readonly SecurityFindingRow[];
  readonly total: number;
  readonly count: number;
  readonly truncated?: boolean;
  readonly deduplicated_count?: number;
}

export interface SecurityAccountBreakdown {
  readonly account_id: string;
  readonly account_name?: string;
  readonly total: number;
  readonly critical: number;
  readonly high: number;
  readonly medium: number;
  readonly low: number;
  readonly inspector_count?: number;
  readonly guardduty_count?: number;
  readonly securityhub_count?: number;
  readonly collector_cap_reached?: boolean;
}

export interface SecurityCountBucket {
  readonly key: string;
  readonly label?: string;
  readonly count: number;
  readonly critical?: number;
  readonly high?: number;
}

export interface SecurityFindingsSummary {
  readonly total: number;
  readonly by_severity: Readonly<Record<string, number>>;
  readonly by_source_tool: Readonly<Record<string, number>>;
  readonly by_account: readonly SecurityAccountBreakdown[];
  readonly by_finding_type: readonly SecurityCountBucket[];
  readonly delegated_admin_duplicates_hidden?: number;
}

export interface ToxicHostRow {
  readonly host_uid: string;
  readonly resource_id: string;
  readonly name: string;
  readonly instance_profile?: string;
  readonly account_id: string;
  readonly account_name?: string;
  readonly region?: string;
  readonly risk_score: number;
  readonly severity: string;
  readonly rule_ids: readonly string[];
  readonly rule_titles: readonly string[];
  readonly hit_count: number;
  readonly risk_factors: readonly string[];
  readonly summary?: string;
  readonly owning_repo_id?: string;
  readonly owning_repo_slug?: string;
}

export interface HostBlastRadiusResult {
  readonly host: {
    readonly uid: string;
    readonly resource_id: string;
    readonly name: string;
    readonly account_id?: string;
    readonly account_name?: string;
    readonly region?: string;
    readonly public_ip?: string;
    readonly private_ip?: string;
    readonly vpc_id?: string;
    readonly instance_profile?: string;
  };
  readonly iam_blast_radius: {
    readonly observed: boolean;
    readonly roles: readonly string[];
    readonly policies: readonly string[];
    readonly escalations: readonly string[];
    readonly summary?: string;
  };
  readonly network_exposure: {
    readonly observed: boolean;
    readonly public_exposure: boolean;
    readonly security_groups: readonly {
      readonly uid: string;
      readonly name: string;
      readonly risky_rules: readonly string[];
    }[];
    readonly ingress_summary?: string;
  };
  readonly lateral_movement: {
    readonly observed: boolean;
    readonly reachable_targets: readonly {
      readonly uid: string;
      readonly name: string;
      readonly resource_type: string;
      readonly path_reason?: string;
    }[];
  };
  readonly data_and_secrets: {
    readonly observed: boolean;
    readonly secrets: readonly string[];
    readonly datastores: readonly string[];
  };
  readonly code_and_iac: {
    readonly observed: boolean;
    readonly owning_repo_id?: string;
    readonly owning_repo_slug?: string;
    readonly remote_url?: string;
    readonly effective_owner?: string;
    readonly terraform_state_address?: string;
    readonly terraform_hcl_handles: readonly {
      readonly file_path: string;
      readonly line_start?: number;
      readonly line_end?: number;
      readonly address?: string;
    }[];
    readonly deployment_pipelines: readonly string[];
  };
  readonly forensic_logs: {
    readonly observed: boolean;
    readonly sinks: readonly string[];
  };
  readonly active_findings: {
    readonly observed: boolean;
    readonly count: number;
    readonly items: readonly {
      readonly finding_id: string;
      readonly source_tool: string;
      readonly severity: string;
      readonly title: string;
      readonly last_seen?: string;
    }[];
  };
}

export interface RemediationResourceRow {
  readonly resource_uid: string;
  readonly resource_id: string;
  readonly resource_name: string;
  readonly resource_type: string;
  readonly account_id: string;
  readonly account_name?: string;
  readonly region?: string;
  readonly critical: number;
  readonly high: number;
  readonly medium: number;
  readonly low: number;
  readonly total_findings: number;
  readonly inspector_count: number;
  readonly guardduty_count: number;
  readonly securityhub_count: number;
  readonly toxic_risk_score?: number;
  readonly owning_repo_id?: string;
  readonly owning_repo_slug?: string;
  readonly effective_owner?: string;
  readonly terraform_state_address?: string;
  readonly terraform_hcl_path?: string;
  readonly collector_cap_reached?: boolean;
}

export interface RemediationActionRow {
  readonly rank: number;
  readonly action_id: string;
  readonly title: string;
  readonly category: string;
  readonly severity: string;
  readonly affected_resources: number;
  readonly finding_count: number;
  readonly account_id?: string;
  readonly account_name?: string;
  readonly repo_id?: string;
  readonly repo_slug?: string;
  readonly effective_owner?: string;
  readonly rationale?: string;
}

export interface CveInventoryRow {
  readonly cve_id: string;
  readonly severity: string;
  readonly count: number;
  readonly kev: boolean;
  readonly package_name?: string;
  readonly ecosystem?: string;
  readonly repo_count?: number;
}

export interface CveCorrelationStage {
  readonly stage: string;
  readonly status: "observed" | "partial" | "missing";
  readonly count: number;
  readonly detail: string;
  readonly items: readonly string[];
}

export interface CveCorrelationDetail {
  readonly cve_id: string;
  readonly severity: string;
  readonly kev: boolean;
  readonly summary?: string;
  readonly stages: readonly CveCorrelationStage[];
  readonly missing_bridges: readonly string[];
}

export interface DependabotReconciliationRow {
  readonly reconciliation_id: string;
  readonly alert_number?: number;
  readonly repository_id: string;
  readonly repository_slug: string;
  readonly package_id: string;
  readonly package_name: string;
  readonly severity: string;
  readonly provider: string;
  readonly provider_state: string;
  readonly reconciliation_status: string;
  readonly cve_ids: readonly string[];
  readonly ghsa_ids: readonly string[];
  readonly manifest_path?: string;
  readonly updated_at?: string;
}

export interface DependabotSummary {
  readonly countUnavailable?: boolean;
  readonly total: number;
  readonly open: number;
  readonly matched: number;
  readonly unmatched: number;
  readonly by_package: readonly SecurityCountBucket[];
  readonly by_repo: readonly SecurityCountBucket[];
  readonly rows: readonly DependabotReconciliationRow[];
}

export type EolLifecycleStatus = "eol" | "support-ending" | "supported" | "unpinned";

export interface EolRuntimeDeclaration {
  readonly repo_id: string;
  readonly repo_name: string;
  readonly relative_path: string;
  readonly line_number?: number;
  readonly source_kind: string;
  readonly spec_kind: string;
  readonly raw_spec: string;
}

export interface EolRuntimeRow {
  readonly runtime: string;
  readonly version: string;
  readonly spec_kind?: string;
  readonly eol_status: EolLifecycleStatus;
  readonly eol_date?: string;
  readonly support_date?: string;
  readonly reason?: string;
  readonly severity: string;
  readonly resource_count: number;
  readonly repo_count: number;
  readonly resource_type?: string;
  readonly account_id?: string;
  readonly account_name?: string;
  readonly sample_resources: readonly string[];
  readonly declarations: readonly EolRuntimeDeclaration[];
}

export interface SecurityGroupRule {
  readonly direction: "ingress" | "egress";
  readonly protocol: string;
  readonly port_range: string;
  readonly target: string;
  readonly is_internet: boolean;
  readonly risk_tag?: string;
}

export interface SecurityGroupRow {
  readonly uid: string;
  readonly group_id: string;
  readonly name: string;
  readonly account_id: string;
  readonly account_name?: string;
  readonly region?: string;
  readonly vpc_id?: string;
  readonly attached_count: number;
  readonly attached_resources: readonly {
    readonly uid: string;
    readonly resource_id: string;
    readonly name: string;
    readonly resource_type: string;
  }[];
  readonly risk_flags: readonly string[];
  readonly rules: readonly SecurityGroupRule[];
}

export interface CloudflareWafRuleSummary {
  readonly rule_id: string;
  readonly ref?: string;
  readonly action: string;
  readonly enabled: boolean;
  readonly description?: string;
  readonly category?: string;
  readonly expression_fingerprint?: string;
}

export interface CloudflareEdgeRecord {
  readonly uid: string;
  readonly resource_type: string;
  readonly name: string;
  readonly zone_id?: string;
  readonly zone_name?: string;
  readonly phase?: string;
  readonly kind?: string;
  readonly rule_count?: number;
  readonly enabled_rule_count?: number;
  readonly action_counts?: Readonly<Record<string, number>>;
  readonly managed_ruleset_refs?: readonly string[];
  readonly rule_summaries?: readonly CloudflareWafRuleSummary[];
  readonly rule_summaries_truncated?: boolean;
  readonly dns_record_type?: string;
  readonly targets?: readonly string[];
  readonly ttl?: number;
  readonly proxied?: boolean | null;
  readonly origin_bypass_state: "protected" | "bypass_risk" | "unknown";
  readonly origin_bypass_reason?: string;
  readonly matched_origin_uid?: string;
  readonly matched_origin_name?: string;
  readonly status?: string;
  readonly downstream_toxic_count?: number;
}

export interface CloudflareZoneDnsRecord {
  readonly record_uid: string;
  readonly hosted_zone_name: string;
  readonly record_name: string;
  readonly record_type: string;
  readonly targets: readonly string[];
  readonly ttl?: number;
  readonly target_cloud_resource_uid?: string;
}

export interface CloudflareEdgeSummary {
  readonly dns_records: number;
  readonly zones: number;
  readonly waf_rulesets: number;
  readonly access_apps: number;
  readonly bypass_risk_count: number;
  readonly records: readonly CloudflareEdgeRecord[];
}

export interface SecretFindingRow {
  readonly id: string;
  readonly rule_id: string;
  readonly category: string;
  readonly severity: string;
  readonly repository_id: string;
  readonly repository_slug: string;
  readonly file_path: string;
  readonly line_number?: number;
  readonly redacted_snippet?: string;
  readonly is_noise_path: boolean;
}

export interface CorrelationBridgeMetric {
  readonly key: string;
  readonly label: string;
  readonly matched: number;
  readonly total: number;
  readonly percent: number;
  readonly collector_kinds: readonly string[];
  readonly hint: string;
}

export interface CollectorFleetRow {
  readonly instance_id: string;
  readonly collector_kind: string;
  readonly display_name: string;
  readonly health: string;
  readonly promotion_state: string;
  readonly reducer_readback: string;
  readonly claim_state: string;
  readonly observation_count: number;
  readonly last_observed_at?: string;
  readonly detail?: string;
  readonly blockers: readonly string[];
  readonly recommended_next_action?: string;
  readonly telemetry_handles: readonly string[];
}

export interface ReducerDomainBacklogRow {
  readonly domain: string;
  readonly outstanding: number;
  readonly retrying: number;
  readonly in_flight: number;
  readonly dead_letter: number;
  readonly oldest_age_seconds: number;
}

export interface SecurityCoverageData {
  readonly bridges: readonly CorrelationBridgeMetric[];
  readonly collectors: readonly CollectorFleetRow[];
  readonly health_counts: {
    readonly observed: number;
    readonly degraded: number;
    readonly registered: number;
    readonly disabled: number;
    readonly total: number;
  };
  readonly promotion_counts: {
    readonly implemented: number;
    readonly partial: number;
    readonly failed: number;
    readonly stale: number;
    readonly disabled: number;
    readonly unsupported: number;
    readonly total: number;
  };
  readonly posture_collector_mismatch?: string;
  readonly reducer_domains: readonly ReducerDomainBacklogRow[];
  readonly queue_outstanding: number;
  readonly queue_retrying: number;
  readonly queue_dead_letter: number;
  readonly latest_failure?: {
    readonly at: string;
    readonly domain: string;
    readonly failure_class: string;
    readonly scope_id: string;
  };
}
