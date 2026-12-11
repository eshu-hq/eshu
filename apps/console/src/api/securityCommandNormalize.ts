// api/securityCommandNormalize.ts
// Pure normalization, client-side delegated-admin dedup, host grouping, and
// safe field extraction across live pre-Wave-2 and Wave-2 Eshu API responses.

import type {
  CloudflareEdgeRecord,
  CloudflareWafRuleSummary,
  CollectorFleetRow,
  CorrelationBridgeMetric,
  CveCorrelationDetail,
  CveCorrelationStage,
  DependabotReconciliationRow,
  EolLifecycleStatus,
  EolRuntimeDeclaration,
  EolRuntimeRow,
  HostBlastRadiusResult,
  ReducerDomainBacklogRow,
  RemediationActionRow,
  RemediationResourceRow,
  SecretFindingRow,
  SecurityAccountBreakdown,
  SecurityCountBucket,
  SecurityFindingRow,
  SecurityFindingsSummary,
  SecurityGroupRow,
  SecurityGroupRule,
  ToxicHostRow,
} from "./securityCommandTypes";

export type JsonMap = Readonly<Record<string, unknown>>;

export function asRecord(value: unknown): JsonMap {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as JsonMap)
    : {};
}

export function asArray(value: unknown): readonly unknown[] {
  return Array.isArray(value) ? value : [];
}

export function asString(value: unknown, fallback = ""): string {
  return typeof value === "string" ? value : fallback;
}

export function asNumber(value: unknown, fallback = 0): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

export function asBoolean(value: unknown): boolean | null {
  return typeof value === "boolean" ? value : null;
}

export function asStringList(value: unknown): readonly string[] {
  return asArray(value).filter((v): v is string => typeof v === "string" && v.length > 0);
}

export function severityRank(sev: string): number {
  switch (sev.toUpperCase()) {
    case "CRITICAL":
      return 4;
    case "HIGH":
      return 3;
    case "MEDIUM":
      return 2;
    case "LOW":
      return 1;
    default:
      return 0;
  }
}

export function normalizeFindingRow(raw: unknown): SecurityFindingRow {
  const m = asRecord(raw);
  const affected = asArray(m.affected_resources ?? m.resources).map((item) => {
    const r = asRecord(item);
    return {
      uid: asString(r.uid || r.resource_uid || r.id),
      resource_id: asString(r.resource_id || r.id || r.uid),
      resource_type: asString(r.resource_type || r.type || "cloud_resource"),
      name: asString(r.name || r.resource_name) || undefined,
      account_id: asString(r.account_id) || undefined,
      account_name: asString(r.account_name) || undefined,
      region: asString(r.region) || undefined,
    };
  });
  const sev = asString(m.severity_label || m.severity, "UNKNOWN").toUpperCase();
  const uid = asString(m.uid || m.finding_id || m.id);
  return {
    uid,
    finding_id: asString(m.finding_id || m.id || uid),
    dedup_key: asString(m.dedup_key || uid),
    source_tool: asString(m.source_service || m.source_tool || m.source || m.provider || "unknown"),
    finding_type: asString(m.finding_type || m.type || m.category || "finding"),
    title: asString(m.title || m.finding_type || uid),
    description: asString(m.description) || undefined,
    severity: sev,
    severity_rank: asNumber(m.severity_rank, severityRank(sev)),
    status: asString(m.workflow_status || m.record_state || m.status || "ACTIVE"),
    account_id: asString(m.account_id || affected[0]?.account_id || "unknown"),
    account_name: asString(m.account_name || affected[0]?.account_name) || undefined,
    region: asString(m.region || affected[0]?.region) || undefined,
    event_count: typeof m.event_count === "number" ? m.event_count : undefined,
    first_seen: asString(m.first_seen_at || m.first_seen || m.created_at) || undefined,
    last_seen:
      asString(m.last_seen_at || m.last_seen || m.updated_at || m.observed_at) || undefined,
    cve_id: asString(m.cve_id) || undefined,
    package_name: asString(m.package_name) || undefined,
    exploit_available: asBoolean(m.exploit_available),
    fix_available: asBoolean(m.fix_available),
    affected_resources: affected,
    delegated_admin_duplicates:
      typeof m.delegated_admin_duplicates === "number" ? m.delegated_admin_duplicates : undefined,
  };
}

// Collapse delegated-admin duplicate copies that share identical dedup_key,
// always preferring the member-account copy that carries affected_resources.
export function collapseDelegatedAdminFindings(rows: readonly SecurityFindingRow[]): {
  readonly findings: readonly SecurityFindingRow[];
  readonly hiddenCount: number;
} {
  const ordered: SecurityFindingRow[] = [];
  const indexByKey = new Map<string, number>();
  const dupeCounts = new Map<string, number>();
  let hidden = 0;

  for (const row of rows) {
    const key = row.dedup_key.trim() || row.uid.trim();
    if (!key) {
      ordered.push(row);
      continue;
    }
    const existingIdx = indexByKey.get(key);
    if (existingIdx === undefined) {
      indexByKey.set(key, ordered.length);
      ordered.push(row);
      dupeCounts.set(key, row.delegated_admin_duplicates ?? 0);
      continue;
    }
    hidden += 1;
    dupeCounts.set(key, (dupeCounts.get(key) ?? 0) + 1);
    const existing = ordered[existingIdx];
    if (row.affected_resources.length > existing.affected_resources.length) {
      ordered[existingIdx] = row;
    }
  }

  const findings = ordered.map((row) => {
    const key = row.dedup_key.trim() || row.uid.trim();
    if (!key) return row;
    const dupes = dupeCounts.get(key) ?? 0;
    return dupes > 0 ? { ...row, delegated_admin_duplicates: dupes } : row;
  });
  return { findings, hiddenCount: hidden };
}

export function normalizeFindingsSummary(
  accountRaw: unknown,
  serviceRaw?: unknown,
  typeRaw?: unknown,
): SecurityFindingsSummary {
  const m = asRecord(accountRaw);
  const bySeverity: Record<string, number> = {};
  const bySeverityRaw = asRecord(m.by_severity);
  for (const [k, v] of Object.entries(bySeverityRaw)) {
    bySeverity[k.toUpperCase()] = asNumber(v);
  }

  const bySourceTool: Record<string, number> = {};
  const byToolRaw = asRecord(m.by_source_tool ?? m.by_source);
  for (const [k, v] of Object.entries(byToolRaw)) {
    bySourceTool[k] = asNumber(v);
  }
  for (const g of asArray(asRecord(serviceRaw).groups)) {
    const gm = asRecord(g);
    const key = asString(gm.key);
    if (key) bySourceTool[key] = asNumber(gm.count);
  }

  const rawAccountGroups =
    asArray(m.by_account).length > 0 ? asArray(m.by_account) : asArray(m.groups);
  const byAccount: SecurityAccountBreakdown[] = rawAccountGroups.map((entry) => {
    const a = asRecord(entry);
    const sevMap = asRecord(a.by_severity);
    const crit = asNumber(a.critical, asNumber(sevMap.critical ?? sevMap.CRITICAL));
    const high = asNumber(a.high, asNumber(sevMap.high ?? sevMap.HIGH));
    const med = asNumber(a.medium, asNumber(sevMap.medium ?? sevMap.MEDIUM));
    const low = asNumber(a.low, asNumber(sevMap.low ?? sevMap.LOW));
    const total = asNumber(a.total ?? a.count, crit + high + med + low);
    const insp = typeof a.inspector_count === "number" ? a.inspector_count : undefined;
    return {
      account_id: asString(a.account_id || a.key || "unknown"),
      account_name: asString(a.account_name || a.name) || undefined,
      total,
      critical: crit,
      high,
      medium: med,
      low,
      inspector_count: insp,
      guardduty_count: typeof a.guardduty_count === "number" ? a.guardduty_count : undefined,
      securityhub_count: typeof a.securityhub_count === "number" ? a.securityhub_count : undefined,
      collector_cap_reached:
        typeof a.collector_cap_reached === "boolean"
          ? a.collector_cap_reached
          : insp !== undefined && insp >= 500,
    };
  });

  if (Object.keys(bySeverity).length === 0 && byAccount.length > 0) {
    bySeverity.CRITICAL = byAccount.reduce((acc, a) => acc + a.critical, 0);
    bySeverity.HIGH = byAccount.reduce((acc, a) => acc + a.high, 0);
    bySeverity.MEDIUM = byAccount.reduce((acc, a) => acc + a.medium, 0);
    bySeverity.LOW = byAccount.reduce((acc, a) => acc + a.low, 0);
  }

  const rawTypeGroups =
    asArray(asRecord(typeRaw).groups).length > 0
      ? asArray(asRecord(typeRaw).groups)
      : asArray(m.by_finding_type ?? m.top_finding_types);
  const byType: SecurityCountBucket[] = rawTypeGroups.map((entry) => {
    const t = asRecord(entry);
    const sevMap = asRecord(t.by_severity);
    const key = asString(t.finding_type || t.key || t.type);
    return {
      key,
      label: asString(t.label || key),
      count: asNumber(t.count ?? t.total),
      critical:
        typeof t.critical === "number" ? t.critical : asNumber(sevMap.critical ?? sevMap.CRITICAL),
      high: typeof t.high === "number" ? t.high : asNumber(sevMap.high ?? sevMap.HIGH),
    };
  });

  return {
    total: asNumber(
      m.total_findings ?? m.total,
      Object.values(bySeverity).reduce((acc, n) => acc + n, 0),
    ),
    by_severity: bySeverity,
    by_source_tool: bySourceTool,
    by_account: byAccount,
    by_finding_type: byType,
    delegated_admin_duplicates_hidden:
      typeof m.delegated_admin_duplicates_hidden === "number"
        ? m.delegated_admin_duplicates_hidden
        : asNumber(asRecord(m.totals).cross_tool_deduped, 0) || undefined,
  };
}

// Merge multiple toxic-combination rule hits onto 1 row per unique host so
// hosts do not repeat across rules in View 2.
export function normalizeAndGroupToxicHosts(raw: unknown): readonly ToxicHostRow[] {
  const m = asRecord(raw);
  const items = asArray(m.findings ?? m.combinations ?? m.hosts ?? m.results ?? raw);
  const grouped = new Map<string, ToxicHostRow>();

  for (const item of items) {
    const r = asRecord(item);
    const host = asRecord(r.host ?? r.resource ?? r);
    const resourceId = asString(host.resource_id || r.resource_id || host.id || host.uid);
    const hostUid = asString(host.uid || r.host_uid || resourceId);
    const key = resourceId || hostUid;
    if (!key) continue;

    const ruleId = asString(r.rule_id || r.combination_id || "toxic-rule");
    const ruleTitle = asString(r.rule_title || r.title || r.rule_name || ruleId);
    const factors = asArray(r.factors ?? r.risk_factors ?? r.signals)
      .map((f) =>
        typeof f === "string" ? f : asString(asRecord(f).summary || asRecord(f).factor_id),
      )
      .filter(Boolean);
    const score = asNumber(r.risk_score ?? r.score, 0);
    const sev = asString(r.severity, score >= 80 ? "CRITICAL" : "HIGH").toUpperCase();
    const existing = grouped.get(key);

    if (!existing) {
      grouped.set(key, {
        host_uid: hostUid,
        resource_id: resourceId || hostUid,
        name: asString(host.name || host.instance_profile || resourceId || hostUid),
        instance_profile: asString(host.instance_profile) || undefined,
        account_id: asString(host.account_id || r.account_id || "unknown"),
        account_name: asString(host.account_name || r.account_name) || undefined,
        region: asString(host.region || r.region) || undefined,
        risk_score: score,
        severity: sev,
        rule_ids: asStringList(r.rule_ids).length > 0 ? asStringList(r.rule_ids) : [ruleId],
        rule_titles:
          asStringList(r.rule_titles).length > 0 ? asStringList(r.rule_titles) : [ruleTitle],
        hit_count: asNumber(r.matched_rule_count ?? r.hit_count, 1),
        risk_factors: factors,
        summary: asString(r.summary || r.description) || undefined,
        owning_repo_id: asString(r.owning_repo_id || host.owning_repo_id) || undefined,
        owning_repo_slug: asString(r.owning_repo_slug || host.owning_repo_slug) || undefined,
      });
      continue;
    }

    const mergedRules = Array.from(new Set([...existing.rule_ids, ruleId]));
    const mergedTitles = Array.from(new Set([...existing.rule_titles, ruleTitle]));
    const mergedFactors = Array.from(new Set([...existing.risk_factors, ...factors]));
    const maxScore = Math.max(existing.risk_score, score);
    const higherSev = severityRank(sev) > severityRank(existing.severity) ? sev : existing.severity;

    grouped.set(key, {
      ...existing,
      risk_score: maxScore,
      severity: higherSev,
      rule_ids: mergedRules,
      rule_titles: mergedTitles,
      hit_count: existing.hit_count + 1,
      risk_factors: mergedFactors,
      name:
        existing.name === existing.resource_id && asString(host.name)
          ? asString(host.name)
          : existing.name,
      instance_profile: existing.instance_profile ?? (asString(host.instance_profile) || undefined),
    });
  }

  return Array.from(grouped.values()).sort(
    (a, b) => b.risk_score - a.risk_score || b.hit_count - a.hit_count,
  );
}

export function normalizeHostBlastRadius(
  raw: unknown,
  fallbackHostId: string,
): HostBlastRadiusResult {
  const m = asRecord(raw);
  const host = asRecord(m.host ?? m.subject);
  const iam = asRecord(m.iam_blast_radius ?? m.iam ?? m.identity_blast_radius);
  const net = asRecord(m.ingress_edge ?? m.network_exposure ?? m.network ?? m.internet_exposure);
  const lat = asRecord(m.vpc_lateral_reachability ?? m.lateral_movement ?? m.lateral);
  const posture = asRecord(m.host_posture_and_cves);
  const dataSec = asRecord(m.data_and_secrets ?? m.secrets_and_data ?? m.secrets);
  const codeRoot = asRecord(
    m.code_and_iac_ownership ?? m.code_and_iac ?? m.authoritative ?? m.ownership,
  );
  const authCode = asRecord(codeRoot.authoritative);
  const logs = asRecord(m.forensic_log_locations ?? m.forensic_logs ?? m.logging);
  const findings = asRecord(m.active_security_findings ?? m.active_findings ?? m.findings);

  const roles = [...asArray(iam.roles), ...asArray(iam.assumable_roles)]
    .map((r) =>
      typeof r === "string" ? r : asString(asRecord(r).name || asRecord(r).arn || asRecord(r).uid),
    )
    .filter(Boolean);
  const policies = [
    ...asArray(iam.policies),
    ...asArray(iam.broad_wildcard_grants).map((g) => {
      const gm = asRecord(g);
      return `${asString(gm.service || "*")}:${asStringList(gm.actions).join(",") || "*"}`;
    }),
  ]
    .map((p) => (typeof p === "string" ? p : asString(asRecord(p).name || asRecord(p).arn)))
    .filter(Boolean);
  const escalations = [
    ...asArray(iam.escalations),
    ...asArray(iam.privilege_escalations),
    ...asArray(iam.escalation_targets).map((e) => {
      const em = asRecord(e);
      const tgt = asRecord(em.target);
      return `${asString(tgt.name || tgt.arn || tgt.uid)} (${asStringList(em.primitives).join(", ")})`;
    }),
  ]
    .map((e) =>
      typeof e === "string"
        ? e
        : asString(asRecord(e).description || asRecord(e).path || asRecord(e).rule),
    )
    .filter(Boolean);

  const sgsFromNet = asArray(net.security_groups).map((sg) => {
    const s = asRecord(sg);
    return {
      uid: asString(s.uid || s.group_id || s.id),
      name: asString(s.name || s.group_name || s.group_id || s.uid),
      risky_rules: asStringList(s.risky_rules ?? s.open_rules ?? s.ingress_rules),
    };
  });
  const entryPoints = asArray(net.entry_points).map((ep) => {
    const e = asRecord(ep);
    const portStr = typeof e.port === "number" ? `:${e.port}` : "";
    return {
      uid: asString(e.uid || e.resource_id),
      name: asString(e.name || e.resource_id || e.uid),
      risky_rules: [
        `${asString(e.resource_type || "entry")} ${asString(e.protocol || "")}${portStr}`.trim(),
        e.origin_bypass_risk ? "origin_bypass_risk" : "",
      ].filter(Boolean),
    };
  });
  const sgs = sgsFromNet.length > 0 ? sgsFromNet : entryPoints;

  const lateralTargets = [
    ...asArray(lat.lateral_peers).map((lp) => {
      const l = asRecord(lp);
      const peer = asRecord(l.peer);
      return {
        uid: asString(peer.uid || peer.arn || peer.name),
        name: asString(peer.name || peer.arn || peer.uid),
        resource_type: asString(peer.resource_type || "cloud_resource"),
        path_reason:
          [...asStringList(l.protocols), ...asStringList(l.port_ranges)].join(" ") || undefined,
      };
    }),
    ...asArray(lat.reachable_targets ?? lat.targets ?? lat.peers).map((t) => {
      const item = asRecord(t);
      return {
        uid: asString(item.uid || item.resource_id || item.id),
        name: asString(item.name || item.resource_id || item.uid),
        resource_type: asString(item.resource_type || item.type || "cloud_resource"),
        path_reason: asString(item.path_reason || item.via || item.edge_type) || undefined,
      };
    }),
  ];

  const effPerms = asArray(iam.effective_permissions);
  const secrets = [
    ...asArray(dataSec.secrets ?? dataSec.accessible_secrets).map((s) =>
      typeof s === "string" ? s : asString(asRecord(s).name || asRecord(s).arn || asRecord(s).uid),
    ),
    ...effPerms
      .filter((p) => asString(asRecord(asRecord(p).target).resource_type).includes("secret"))
      .map((p) => asString(asRecord(asRecord(p).target).name || asRecord(asRecord(p).target).uid)),
  ].filter(Boolean);
  const datastores = [
    ...asArray(dataSec.datastores ?? dataSec.buckets ?? dataSec.databases).map((d) =>
      typeof d === "string"
        ? d
        : asString(asRecord(d).name || asRecord(d).resource_id || asRecord(d).uid),
    ),
    ...effPerms
      .filter((p) => {
        const rt = asString(asRecord(asRecord(p).target).resource_type);
        return (
          rt.includes("s3") || rt.includes("rds") || rt.includes("dynamo") || rt.includes("db")
        );
      })
      .map((p) => asString(asRecord(asRecord(p).target).name || asRecord(asRecord(p).target).uid)),
  ].filter(Boolean);

  const owningRepo = asRecord(codeRoot.owning_repo ?? authCode.owning_repo);
  const reposList =
    asArray(authCode.repositories).length > 0
      ? asArray(authCode.repositories)
      : asArray(codeRoot.repositories);
  const firstRepo = asRecord(reposList[0]);
  const tfStates = asArray(authCode.terraform_state);
  const firstTf = asRecord(tfStates[0]);
  const owningRepoId =
    asString(
      owningRepo.repo_id ||
        owningRepo.id ||
        codeRoot.owning_repo_id ||
        firstRepo.repo_id ||
        firstRepo.id ||
        firstTf.repo_id,
    ) || undefined;
  const owningRepoSlug =
    asString(
      owningRepo.repo_slug ||
        owningRepo.slug ||
        owningRepo.name ||
        codeRoot.owning_repo_slug ||
        firstRepo.repo_slug ||
        firstRepo.name,
    ) || undefined;
  const rawHandles = [
    ...asArray(codeRoot.terraform_hcl_handles ?? codeRoot.hcl_handles),
    ...asArray(authCode.terraform_hcl_handles),
  ];
  const hclHandles = rawHandles.map((h) => {
    const hm = asRecord(h);
    return {
      file_path: asString(hm.file_path || hm.path),
      line_start: typeof hm.line_start === "number" ? hm.line_start : undefined,
      line_end: typeof hm.line_end === "number" ? hm.line_end : undefined,
      address: asString(hm.address || hm.terraform_address) || undefined,
    };
  });
  if (hclHandles.length === 0 && asString(firstTf.file_path)) {
    hclHandles.push({
      file_path: asString(firstTf.file_path),
      line_start: typeof firstTf.line_start === "number" ? firstTf.line_start : undefined,
      line_end: typeof firstTf.line_end === "number" ? firstTf.line_end : undefined,
      address: asString(firstTf.address) || undefined,
    });
  }

  const rawSinks = asArray(logs.sinks ?? logs.log_sinks ?? logs.locations).map((s) =>
    typeof s === "string"
      ? s
      : asString(
          asRecord(s).target_name ||
            asRecord(s).target_arn ||
            asRecord(s).destination ||
            asRecord(s).bucket ||
            asRecord(s).name ||
            asRecord(s).target_uid ||
            asRecord(s).uid,
        ),
  );
  const sinks = Array.from(new Set(rawSinks.filter((s) => s.length > 0)));

  const findingItems = [
    ...asArray(findings.findings ?? findings.items),
    ...asArray(posture.toxic_combinations),
  ].map((f) => {
    const fm = asRecord(f);
    return {
      finding_id: asString(fm.finding_id || fm.uid || fm.id),
      source_tool: asString(fm.source_service || fm.source_tool || fm.source || "security"),
      severity: asString(fm.severity_label || fm.severity, "MEDIUM").toUpperCase(),
      title: asString(fm.title || fm.finding_type || fm.finding_id),
      last_seen: asString(fm.last_seen_at || fm.last_seen || fm.updated_at) || undefined,
    };
  });

  const isPublic = Boolean(
    net.public_ip_associated ??
    net.indirectly_exposed ??
    net.public_exposure ??
    net.internet_facing,
  );
  const tfStateAddress =
    asString(
      codeRoot.terraform_state_address || authCode.terraform_state_address || firstTf.address,
    ) || undefined;

  return {
    host: {
      uid: asString(host.uid || fallbackHostId),
      resource_id: asString(host.resource_id || host.id || fallbackHostId),
      name: asString(host.name || host.instance_profile || host.resource_id || fallbackHostId),
      account_id: asString(host.account_id) || undefined,
      account_name: asString(host.account_name) || undefined,
      region: asString(host.region) || undefined,
      public_ip: asString(host.public_ip) || undefined,
      private_ip: asString(host.private_ip) || undefined,
      vpc_id: asString(host.vpc_id) || undefined,
      instance_profile: asString(host.instance_profile || host.instance_profile_arn) || undefined,
    },
    iam_blast_radius: {
      observed: roles.length > 0 || policies.length > 0 || escalations.length > 0,
      roles,
      policies,
      escalations,
      summary: asString(iam.summary) || undefined,
    },
    network_exposure: {
      observed:
        sgs.length > 0 ||
        typeof net.public_ip_associated === "boolean" ||
        typeof net.public_exposure === "boolean",
      public_exposure: isPublic,
      security_groups: sgs,
      ingress_summary: asString(net.waf_posture || net.summary || net.ingress_summary) || undefined,
    },
    lateral_movement: {
      observed: lateralTargets.length > 0,
      reachable_targets: lateralTargets,
    },
    data_and_secrets: {
      observed: secrets.length > 0 || datastores.length > 0,
      secrets: Array.from(new Set(secrets)),
      datastores: Array.from(new Set(datastores)),
    },
    code_and_iac: {
      observed: Boolean(owningRepoId || owningRepoSlug || tfStateAddress || hclHandles.length > 0),
      owning_repo_id: owningRepoId,
      owning_repo_slug: owningRepoSlug,
      remote_url: asString(owningRepo.remote_url || codeRoot.remote_url) || undefined,
      effective_owner:
        asString(codeRoot.effective_owner || authCode.effective_owner || codeRoot.codeowners) ||
        undefined,
      terraform_state_address: tfStateAddress,
      terraform_hcl_handles: hclHandles.filter((h) => h.file_path.length > 0),
      deployment_pipelines: [
        ...asStringList(codeRoot.deployment_pipelines ?? codeRoot.pipelines),
        ...asStringList(authCode.deployment_pipelines),
      ],
    },
    forensic_logs: {
      observed: sinks.length > 0,
      sinks,
    },
    active_findings: {
      observed: findingItems.length > 0,
      count: asNumber(findings.count, findingItems.length),
      items: findingItems,
    },
  };
}

export function normalizeRemediationResources(raw: unknown): readonly RemediationResourceRow[] {
  const m = asRecord(raw);
  return asArray(m.resources ?? m.items ?? raw).map((item) => {
    const r = asRecord(item);
    const sevMap = asRecord(r.by_severity);
    return {
      resource_uid: asString(r.resource_uid || r.uid || r.resource_id),
      resource_id: asString(r.resource_id || r.id || r.uid),
      resource_name: asString(r.resource_name || r.name || r.resource_id || r.uid),
      resource_type: asString(r.resource_type || r.type || "cloud_resource"),
      account_id: asString(r.account_id || "unknown"),
      account_name: asString(r.account_name) || undefined,
      region: asString(r.region) || undefined,
      critical: asNumber(r.critical, asNumber(sevMap.critical ?? sevMap.CRITICAL)),
      high: asNumber(r.high, asNumber(sevMap.high ?? sevMap.HIGH)),
      medium: asNumber(r.medium, asNumber(sevMap.medium ?? sevMap.MEDIUM)),
      low: asNumber(r.low, asNumber(sevMap.low ?? sevMap.LOW)),
      total_findings: asNumber(r.total_findings ?? r.total),
      inspector_count: asNumber(r.inspector2_count ?? r.inspector_count),
      guardduty_count: asNumber(r.guardduty_count),
      securityhub_count: asNumber(r.securityhub_count),
      toxic_risk_score:
        typeof r.toxic_risk_score === "number" && r.toxic_risk_score > 0
          ? r.toxic_risk_score
          : undefined,
      owning_repo_id: asString(r.repo_id || r.owning_repo_id) || undefined,
      owning_repo_slug: asString(r.repo_slug || r.owning_repo_slug) || undefined,
      effective_owner: asString(r.effective_owner) || undefined,
      terraform_state_address: asString(r.terraform_state_address) || undefined,
      terraform_hcl_path: asString(r.terraform_hcl_path) || undefined,
      collector_cap_reached:
        typeof r.collector_cap_reached === "boolean" ? r.collector_cap_reached : undefined,
    };
  });
}

// Fallback rollup when Wave 2 GET /security/remediation/resources is not yet
// deployed on the connected backend: builds per-resource rollups from live findings.
export function synthesizeRemediationResourcesFromFindings(
  findings: readonly SecurityFindingRow[],
  toxicHosts: readonly ToxicHostRow[],
): readonly RemediationResourceRow[] {
  const toxicById = new Map<string, ToxicHostRow>();
  for (const t of toxicHosts) {
    toxicById.set(t.resource_id, t);
    toxicById.set(t.host_uid, t);
  }
  const map = new Map<string, RemediationResourceRow>();

  for (const f of findings) {
    const targets =
      f.affected_resources.length > 0
        ? f.affected_resources
        : [
            {
              uid: `account:${f.account_id}`,
              resource_id: f.account_id,
              resource_type: "aws_account",
              name: f.account_name ?? f.account_id,
              account_id: f.account_id,
              account_name: f.account_name,
              region: f.region,
            },
          ];

    for (const target of targets) {
      const key = target.resource_id || target.uid;
      const toxic = toxicById.get(key) ?? toxicById.get(target.uid);
      const prev = map.get(key) ?? {
        resource_uid: target.uid || key,
        resource_id: key,
        resource_name: target.name || toxic?.name || key,
        resource_type: target.resource_type || "cloud_resource",
        account_id: target.account_id || f.account_id,
        account_name: target.account_name || f.account_name || toxic?.account_name,
        region: target.region || f.region || toxic?.region,
        critical: 0,
        high: 0,
        medium: 0,
        low: 0,
        total_findings: 0,
        inspector_count: 0,
        guardduty_count: 0,
        securityhub_count: 0,
        toxic_risk_score: toxic?.risk_score,
        owning_repo_id: toxic?.owning_repo_id,
        owning_repo_slug: toxic?.owning_repo_slug,
      };

      const sev = f.severity.toUpperCase();
      const tool = f.source_tool.toLowerCase();
      map.set(key, {
        ...prev,
        critical: prev.critical + (sev === "CRITICAL" ? 1 : 0),
        high: prev.high + (sev === "HIGH" ? 1 : 0),
        medium: prev.medium + (sev === "MEDIUM" ? 1 : 0),
        low: prev.low + (sev === "LOW" ? 1 : 0),
        total_findings: prev.total_findings + 1,
        inspector_count: prev.inspector_count + (tool.includes("inspector") ? 1 : 0),
        guardduty_count: prev.guardduty_count + (tool.includes("guardduty") ? 1 : 0),
        securityhub_count:
          prev.securityhub_count + (tool.includes("securityhub") || tool.includes("hub") ? 1 : 0),
      });
    }
  }

  return Array.from(map.values()).sort(
    (a, b) =>
      b.critical - a.critical ||
      b.high - a.high ||
      (b.toxic_risk_score ?? 0) - (a.toxic_risk_score ?? 0) ||
      b.total_findings - a.total_findings,
  );
}

export function normalizeRemediationActions(raw: unknown): readonly RemediationActionRow[] {
  const m = asRecord(raw);
  return asArray(m.actions ?? m.remediation_actions ?? raw).map((item, idx) => {
    const a = asRecord(item);
    return {
      rank: asNumber(a.rank, idx + 1),
      action_id: asString(a.action_id || a.id || `action-${idx + 1}`),
      title: asString(a.title || a.action || a.summary || "Remediation action"),
      category: asString(a.category || a.type || a.source_tool || "security"),
      severity: asString(a.severity || "HIGH").toUpperCase(),
      affected_resources: asNumber(a.affected_resources ?? a.resource_count, 1),
      finding_count: asNumber(a.finding_count ?? a.findings_resolved ?? a.count, 1),
      account_id: asString(a.account_id) || undefined,
      account_name: asString(a.account_name) || undefined,
      repo_id: asString(a.repo_id || a.repository_id) || undefined,
      repo_slug: asString(a.repo_slug || a.repository_slug || a.repo_name) || undefined,
      effective_owner: asString(a.effective_owner || a.owner) || undefined,
      rationale: asString(a.rationale || a.description || a.impact) || undefined,
    };
  });
}

export function normalizeCveCorrelation(raw: unknown, cveId: string): CveCorrelationDetail {
  const m = asRecord(raw);
  const advisory = asRecord(m.vulnerability ?? m.advisory);
  const repos = asArray(m.code_impact ?? m.repositories ?? m.code_repositories);
  const alerts = asArray(m.security_alerts ?? m.dependabot_alerts);
  const containers = asRecord(m.containers_and_sboms);
  const images = [
    ...asArray(containers.container_images),
    ...asArray(containers.sbom_attachments),
    ...asArray(m.container_images ?? m.oci_images ?? m.images),
  ];
  const runtime = asArray(
    m.cloud_runtime ?? m.cloud_resources ?? m.runtime_workloads ?? m.workloads,
  );
  const toxic = asArray(m.blast_radius ?? m.toxic_hosts ?? m.toxic_combinations);

  const stageLabel = (item: unknown): string => {
    if (typeof item === "string") return item;
    const r = asRecord(item);
    return asString(
      r.repository_name ||
        r.repo_slug ||
        r.repository_id ||
        r.image_ref ||
        r.digest ||
        r.subject_digest ||
        r.host_uid ||
        r.name ||
        r.resource_id ||
        r.title ||
        r.package_name ||
        r.id ||
        r.uid,
    );
  };

  const stages: CveCorrelationStage[] = [
    {
      stage: "1 · Advisory",
      status: Object.keys(advisory).length > 0 ? "observed" : "partial",
      count: Object.keys(advisory).length > 0 ? 1 : 0,
      detail: asString(
        advisory.summary || advisory.title || m.summary || "NVD / OSV / GHSA metadata",
      ),
      items: [...asStringList(advisory.ghsa_ids), asString(advisory.ghsa_id || cveId)]
        .filter(Boolean)
        .slice(0, 3),
    },
    {
      stage: "2 · Code Repos",
      status: repos.length > 0 ? "observed" : "missing",
      count: repos.length,
      detail:
        repos.length > 0
          ? `${repos.length} repositories declare vulnerable package`
          : "No code lockfile match observed",
      items: repos.slice(0, 6).map(stageLabel).filter(Boolean),
    },
    {
      stage: "3 · Dependabot",
      status: alerts.length > 0 ? "observed" : "missing",
      count: alerts.length,
      detail:
        alerts.length > 0
          ? `${alerts.length} GitHub Dependabot alert reconciliations`
          : "No Dependabot alert admitted",
      items: alerts.slice(0, 6).map(stageLabel).filter(Boolean),
    },
    {
      stage: "4 · OCI / SBOM",
      status: images.length > 0 ? "observed" : "missing",
      count: images.length,
      detail:
        images.length > 0
          ? `${images.length} container images / SBOM digests`
          : "No OCI/SBOM bridge observed",
      items: images.slice(0, 6).map(stageLabel).filter(Boolean),
    },
    {
      stage: "5 · Cloud Runtime",
      status: runtime.length > 0 ? "observed" : "missing",
      count: runtime.length,
      detail:
        runtime.length > 0
          ? `${runtime.length} running cloud/K8s findings`
          : "No runtime workload bridge",
      items: runtime.slice(0, 6).map(stageLabel).filter(Boolean),
    },
    {
      stage: "6 · Toxic Hosts",
      status: toxic.length > 0 ? "observed" : "missing",
      count: toxic.length,
      detail:
        toxic.length > 0
          ? `${toxic.length} internet/IAM toxic combinations`
          : "No toxic host overlap",
      items: toxic.slice(0, 6).map(stageLabel).filter(Boolean),
    },
  ];

  const missingBridges = asArray(m.missing_bridges)
    .map((b) =>
      typeof b === "string"
        ? b
        : `${asString(asRecord(b).stage)}: ${asString(asRecord(b).detail || asRecord(b).code)}`,
    )
    .filter(Boolean);

  return {
    cve_id: asString(m.cve_id || cveId),
    severity: asString(
      advisory.severity_label || m.severity || advisory.severity || "HIGH",
    ).toUpperCase(),
    kev: Boolean(advisory.known_exploited ?? m.kev ?? advisory.kev ?? advisory.in_kev),
    summary: asString(advisory.summary || m.summary) || undefined,
    stages,
    missing_bridges: missingBridges,
  };
}

export function normalizeDependabotRow(raw: unknown): DependabotReconciliationRow {
  const r = asRecord(raw);
  const pa = asRecord(r.provider_alert);
  const repoId = asString(r.repository_id || r.repo_id || pa.repository_id);
  const pkgId = asString(r.package_id || pa.package_id);
  const sourceUrl = asString(r.source_url || pa.source_url);
  // Extract owner/repo from GitHub source_url (https://github.com/owner/repo/security/...)
  const urlSlugMatch = sourceUrl.match(/github\.com\/([^/]+\/[^/]+)\//i);
  const alertIdSlugMatch = asString(pa.provider_alert_id).match(/github:([^:]+):/i);
  const repoSlug =
    asString(r.repository_slug || r.repo_slug || r.repository_name || pa.repository_name) ||
    urlSlugMatch?.[1] ||
    alertIdSlugMatch?.[1] ||
    repoId;
  return {
    reconciliation_id: asString(r.reconciliation_id || r.id),
    alert_number:
      typeof r.alert_number === "number"
        ? r.alert_number
        : typeof pa.provider_alert_number === "number"
          ? pa.provider_alert_number
          : undefined,
    repository_id: repoId,
    repository_slug: repoSlug,
    package_id: pkgId,
    package_name: asString(r.package_name || pa.package_name || pkgId.split("/").pop() || pkgId),
    severity: asString(r.severity || pa.severity || r.provider_severity || "MEDIUM").toUpperCase(),
    provider: asString(r.provider || pa.provider || "github_dependabot"),
    provider_state: asString(r.provider_state || pa.provider_state || "open"),
    reconciliation_status: asString(r.reconciliation_status || "matched"),
    cve_ids:
      asStringList(r.cve_ids).length > 0 ? asStringList(r.cve_ids) : asStringList(pa.cve_ids),
    ghsa_ids:
      asStringList(r.ghsa_ids).length > 0 ? asStringList(r.ghsa_ids) : asStringList(pa.ghsa_ids),
    manifest_path: asString(r.manifest_path || pa.manifest_path || r.file_path) || undefined,
    updated_at: asString(r.updated_at || pa.updated_at || r.last_observed_at) || undefined,
  };
}

function toEolLifecycleStatus(rawStatus: string): EolLifecycleStatus {
  const s = rawStatus.trim().toLowerCase();
  if (s === "eol") return "eol";
  if (s === "support-ending" || s === "approaching_eol" || s === "approaching-eol") {
    return "support-ending";
  }
  if (s === "supported") return "supported";
  return "unpinned";
}

function eolStatusRank(status: EolLifecycleStatus): number {
  switch (status) {
    case "eol":
      return 4;
    case "support-ending":
      return 3;
    case "unpinned":
      return 2;
    case "supported":
      return 1;
  }
}

function eolSeverityForStatus(status: EolLifecycleStatus): string {
  switch (status) {
    case "eol":
      return "CRITICAL";
    case "support-ending":
      return "HIGH";
    case "supported":
      return "LOW";
    case "unpinned":
      return "UNKNOWN";
  }
}

function describeUnpinnedReason(specKind: string, sourceKind: string): string {
  const src = sourceKind ? ` (${sourceKind})` : "";
  switch (specKind) {
    case "range":
      return `Range constraint${src} — does not pin a single release cycle for EOL lookup; verify the effective pinned version in CI or lockfiles.`;
    case "unresolved":
      return `Dynamic/template version reference${src} — resolved at runtime or CI execution rather than statically pinned.`;
    case "alias":
      return `Symbolic alias${src} — non-numeric tag or local alias without a tracked release cycle.`;
    default:
      return `No tracked EOL cycle${src} — tool is outside the EOL catalog or lacks a pinned major/minor version.`;
  }
}

export function groupRuntimeDeclarations(rawItems: readonly unknown[]): readonly EolRuntimeRow[] {
  interface Accumulator {
    runtime: string;
    version: string;
    specKinds: Set<string>;
    eol_status: EolLifecycleStatus;
    eol_date?: string;
    support_date?: string;
    reason?: string;
    repoNames: Set<string>;
    declarations: EolRuntimeDeclaration[];
  }

  const grouped = new Map<string, Accumulator>();
  for (const raw of rawItems) {
    const r = asRecord(raw);
    const eol = asRecord(r.eol_risk);
    const runtime = asString(r.runtime || eol.product || "runtime");
    const rawSpec = asString(r.raw_spec || r.raw_version || r.version);
    const specKind = asString(r.spec_kind);
    const sourceKind = asString(r.source_kind);
    const eolStatus = toEolLifecycleStatus(asString(eol.status || r.eol_status));
    const version = asString(eol.cycle) || rawSpec || "unpinned";
    const eolDate = asString(eol.eol_date || r.eol_date) || undefined;
    const supportDate = asString(eol.support_date) || undefined;
    const reason =
      asString(eol.reason) ||
      (eolStatus === "unpinned" ? describeUnpinnedReason(specKind, sourceKind) : undefined);

    const repoId = asString(r.repo_id || r.repository_id);
    const repoName = asString(r.repo_name || r.repository_name || repoId);
    const relativePath = asString(r.relative_path || r.file_path);
    const lineNumber =
      typeof r.line_number === "number" && r.line_number > 0 ? r.line_number : undefined;

    const decl: EolRuntimeDeclaration = {
      repo_id: repoId,
      repo_name: repoName || "unknown-repo",
      relative_path: relativePath || "—",
      line_number: lineNumber,
      source_kind: sourceKind || "declaration",
      spec_kind: specKind || "unknown",
      raw_spec: rawSpec || version,
    };

    const key = `${runtime}|${eolStatus}|${version}`;
    const prev = grouped.get(key);
    if (!prev) {
      const repoNames = new Set<string>();
      if (repoName) repoNames.add(repoName);
      const specKinds = new Set<string>();
      if (specKind) specKinds.add(specKind);
      grouped.set(key, {
        runtime,
        version,
        specKinds,
        eol_status: eolStatus,
        eol_date: eolDate,
        support_date: supportDate,
        reason,
        repoNames,
        declarations: [decl],
      });
    } else {
      if (repoName) prev.repoNames.add(repoName);
      if (specKind) prev.specKinds.add(specKind);
      prev.declarations.push(decl);
      if (!prev.eol_date && eolDate) prev.eol_date = eolDate;
      if (!prev.support_date && supportDate) prev.support_date = supportDate;
      if (!prev.reason && reason) prev.reason = reason;
    }
  }

  return Array.from(grouped.values())
    .map<EolRuntimeRow>((acc) => ({
      runtime: acc.runtime,
      version: acc.version,
      spec_kind: Array.from(acc.specKinds).join(" / ") || undefined,
      eol_status: acc.eol_status,
      eol_date: acc.eol_date,
      support_date: acc.support_date,
      reason: acc.reason,
      severity: eolSeverityForStatus(acc.eol_status),
      resource_count: acc.declarations.length,
      repo_count: acc.repoNames.size,
      sample_resources: Array.from(acc.repoNames),
      declarations: acc.declarations,
    }))
    .sort(
      (a, b) =>
        eolStatusRank(b.eol_status) - eolStatusRank(a.eol_status) ||
        b.repo_count - a.repo_count ||
        b.resource_count - a.resource_count ||
        a.runtime.localeCompare(b.runtime),
    );
}

export function normalizeEolRuntimes(raw: unknown): readonly EolRuntimeRow[] {
  const m = asRecord(raw);
  return asArray(m.runtimes ?? m.eol_runtimes ?? m.items ?? raw).map((item) => {
    const r = asRecord(item);
    const eolStatus = toEolLifecycleStatus(asString(r.eol_status || r.status));
    const samples = asStringList(r.sample_resources ?? r.resources);
    return {
      runtime: asString(r.runtime || r.language || r.name || "runtime"),
      version: asString(r.version || r.runtime_version || "unpinned"),
      spec_kind: asString(r.spec_kind) || undefined,
      eol_status: eolStatus,
      eol_date: asString(r.eol_date || r.end_of_life) || undefined,
      support_date: asString(r.support_date) || undefined,
      reason: asString(r.reason) || undefined,
      severity: asString(r.severity || eolSeverityForStatus(eolStatus)).toUpperCase(),
      resource_count: asNumber(r.resource_count ?? r.count, 1),
      repo_count: asNumber(r.repo_count, samples.length || 1),
      resource_type: asString(r.resource_type) || undefined,
      account_id: asString(r.account_id) || undefined,
      account_name: asString(r.account_name) || undefined,
      sample_resources: samples,
      declarations: [],
    };
  });
}

export function normalizeSecurityGroups(raw: unknown): readonly SecurityGroupRow[] {
  const m = asRecord(raw);
  const decodeRule = (rule: unknown, fallbackDir: "ingress" | "egress"): SecurityGroupRule => {
    const rm = asRecord(rule);
    const fromPort = typeof rm.from_port === "number" ? rm.from_port : null;
    const toPort = typeof rm.to_port === "number" ? rm.to_port : null;
    const portRange =
      asString(rm.port_range || rm.ports) ||
      (fromPort !== null && toPort !== null
        ? fromPort === toPort
          ? String(fromPort)
          : `${fromPort}-${toPort}`
        : "all");
    return {
      direction:
        asString(rm.direction) === "egress"
          ? "egress"
          : asString(rm.direction) === "ingress"
            ? "ingress"
            : fallbackDir,
      protocol: asString(rm.ip_protocol || rm.protocol || "tcp"),
      port_range: portRange,
      target: asString(rm.endpoint || rm.target || rm.cidr || rm.destination || "0.0.0.0/0"),
      is_internet: Boolean(rm.is_internet),
      risk_tag: asString(rm.risk_tag) || undefined,
    };
  };

  return asArray(m.security_groups ?? m.resources ?? raw).map((item) => {
    const g = asRecord(item);
    const rules: SecurityGroupRule[] = [
      ...asArray(g.rules).map((r) => decodeRule(r, "ingress")),
      ...asArray(g.ingress_rules).map((r) => decodeRule(r, "ingress")),
      ...asArray(g.egress_rules).map((r) => decodeRule(r, "egress")),
    ];
    const attached = asArray(g.attachments ?? g.attached_resources).map((a) => {
      const am = asRecord(a);
      return {
        uid: asString(am.resource_uid || am.uid || am.eni_uid || am.resource_id),
        resource_id: asString(am.resource_id || am.eni_id || am.id || am.uid),
        name: asString(am.resource_name || am.name || am.resource_id || am.eni_id || am.uid),
        resource_type: asString(am.resource_type || "aws_ec2_instance"),
      };
    });
    return {
      uid: asString(g.uid || g.group_id || g.id),
      group_id: asString(g.resource_id || g.group_id || g.id || g.uid),
      name: asString(g.name || g.group_name || g.resource_id || g.uid),
      account_id: asString(g.account_id || "unknown"),
      account_name: asString(g.account_name) || undefined,
      region: asString(g.region) || undefined,
      vpc_id: asString(g.vpc_id) || undefined,
      attached_count: asNumber(g.attached_eni_count ?? g.attached_count, attached.length),
      attached_resources: attached,
      risk_flags: asStringList(g.risk_flags ?? g.flags),
      rules,
    };
  });
}

function normalizeWafRuleSummaries(raw: unknown): readonly CloudflareWafRuleSummary[] | undefined {
  // The edge/cloudflare API serves rule_summaries as an array; the cloud
  // inventory fallback can carry the reducer-stamped rule_summaries_json
  // string in properties. Accept both, fail closed to undefined.
  let items: readonly unknown[] = asArray(raw);
  if (items.length === 0 && typeof raw === "string" && raw.trim().startsWith("[")) {
    try {
      const parsed: unknown = JSON.parse(raw);
      items = asArray(parsed);
    } catch {
      return undefined;
    }
  }
  if (items.length === 0) return undefined;
  return items.map((item) => {
    const s = asRecord(item);
    return {
      rule_id: asString(s.rule_id || s.id),
      ref: asString(s.ref) || undefined,
      action: asString(s.action),
      enabled: s.enabled === true,
      description: asString(s.description) || undefined,
      category: asString(s.category) || undefined,
      expression_fingerprint: asString(s.expression_fingerprint) || undefined,
    };
  });
}

function normalizeWafActionCounts(raw: unknown): Readonly<Record<string, number>> | undefined {
  let source: JsonMap = asRecord(raw);
  if (Object.keys(source).length === 0 && typeof raw === "string" && raw.trim().startsWith("{")) {
    try {
      source = asRecord(JSON.parse(raw) as unknown);
    } catch {
      return undefined;
    }
  }
  const entries = Object.entries(source).filter(
    (entry): entry is [string, number] => typeof entry[1] === "number" && Number.isFinite(entry[1]),
  );
  return entries.length > 0 ? Object.fromEntries(entries) : undefined;
}

export function normalizeCloudflareRecords(raw: unknown): readonly CloudflareEdgeRecord[] {
  const m = asRecord(raw);
  return asArray(m.records ?? m.resources ?? raw).map((item) => {
    const r = asRecord(item);
    const props = asRecord(r.properties ?? r.metadata);
    const stateRaw = asString(r.origin_bypass_state || props.origin_bypass_state || "unknown");
    const state: CloudflareEdgeRecord["origin_bypass_state"] =
      stateRaw === "protected" || stateRaw === "bypass_risk" ? stateRaw : "unknown";
    const resourceState = asString(r.state || r.status || props.status);
    const explicitProxied = asBoolean(r.proxied ?? props.proxied);
    const inferredProxied =
      explicitProxied !== null
        ? explicitProxied
        : resourceState === "proxied"
          ? true
          : resourceState === "dns_only"
            ? false
            : null;
    return {
      uid: asString(r.uid || r.id),
      resource_type: asString(r.resource_type || r.type || "cloudflare_dns_record"),
      name: asString(r.name || r.hostname || r.resource_id || r.uid),
      zone_id: asString(r.zone_id || props.zone_id) || undefined,
      zone_name: asString(r.zone_name || props.zone_name) || undefined,
      phase: asString(r.phase || props.phase) || undefined,
      kind: asString(r.kind || props.kind) || undefined,
      rule_count:
        typeof (r.rule_count ?? props.rule_count) === "number"
          ? asNumber(r.rule_count ?? props.rule_count)
          : undefined,
      enabled_rule_count:
        typeof (r.enabled_rule_count ?? props.enabled_rule_count) === "number"
          ? asNumber(r.enabled_rule_count ?? props.enabled_rule_count)
          : undefined,
      action_counts: normalizeWafActionCounts(
        r.action_counts ?? r.action_counts_json ?? props.action_counts ?? props.action_counts_json,
      ),
      managed_ruleset_refs: (() => {
        const refs = asStringList(r.managed_ruleset_refs ?? props.managed_ruleset_refs);
        return refs.length > 0 ? refs : undefined;
      })(),
      rule_summaries: normalizeWafRuleSummaries(
        r.rule_summaries ??
          r.rule_summaries_json ??
          props.rule_summaries ??
          props.rule_summaries_json,
      ),
      rule_summaries_truncated:
        asBoolean(r.rule_summaries_truncated ?? props.rule_summaries_truncated) ?? undefined,
      proxied: inferredProxied,
      origin_bypass_state: state,
      origin_bypass_reason:
        asString(r.origin_bypass_reason || props.origin_bypass_reason) || undefined,
      matched_origin_uid: asString(r.matched_origin_uid || props.matched_origin_uid) || undefined,
      matched_origin_name:
        asString(r.matched_origin_name || props.matched_origin_name) || undefined,
      status: resourceState || undefined,
      downstream_toxic_count:
        typeof r.downstream_toxic_count === "number" ? r.downstream_toxic_count : undefined,
    };
  });
}

const NOISE_PATH_PATTERN =
  /(^|\/)(test|tests|__tests__|spec|fixture|fixtures|mock|mocks|testdata|docs|examples?)\//i;

export function normalizeSecretFindings(raw: unknown): readonly SecretFindingRow[] {
  const m = asRecord(raw);
  return asArray(m.findings ?? m.secrets ?? m.matches ?? raw).map((item, idx) => {
    const s = asRecord(item);
    const filePath = asString(s.file_path || s.path || s.relative_path);
    const repoId = asString(s.repository_id || s.repo_id);
    return {
      id: asString(s.id || s.finding_id || `secret-${idx + 1}`),
      rule_id: asString(s.rule_id || s.detector || s.secret_type || "secret"),
      category: asString(s.category || s.secret_type || "credential"),
      severity: asString(s.severity || "HIGH").toUpperCase(),
      repository_id: repoId,
      repository_slug: asString(s.repository_slug || s.repo_slug || s.repository_name || repoId),
      file_path: filePath,
      line_number: typeof s.line_number === "number" ? s.line_number : undefined,
      redacted_snippet: asString(s.redacted_snippet || s.snippet || s.match_preview) || undefined,
      is_noise_path: NOISE_PATH_PATTERN.test(filePath),
    };
  });
}

export function buildCorrelationBridges(postureRaw: unknown): readonly CorrelationBridgeMetric[] {
  const cov = asRecord(asRecord(postureRaw).correlation_coverage);
  const counts = asRecord(cov.observed_counts);
  const pct = (matched: number, total: number): number =>
    total > 0 ? Math.round((matched / total) * 1000) / 10 : 0;

  const mk = (
    key: string,
    label: string,
    explicitPctRaw: unknown,
    matchedVal: number,
    totalVal: number,
    legacyObj: JsonMap,
    collectorKinds: readonly string[],
    hint: string,
  ): CorrelationBridgeMetric => {
    const matched =
      matchedVal || asNumber(legacyObj.matched ?? legacyObj.covered ?? legacyObj.linked);
    const total = totalVal || asNumber(legacyObj.total ?? legacyObj.denominator);
    const explicitPct =
      typeof explicitPctRaw === "number"
        ? explicitPctRaw
        : typeof legacyObj.percent === "number"
          ? legacyObj.percent
          : typeof legacyObj.ratio === "number"
            ? legacyObj.ratio * 100
            : null;
    return {
      key,
      label,
      matched,
      total,
      percent: explicitPct !== null ? Math.round(explicitPct * 10) / 10 : pct(matched, total),
      collector_kinds: collectorKinds,
      hint,
    };
  };

  const imgTotal = asNumber(counts.container_images_total);

  return [
    mk(
      "oci",
      "OCI Digests",
      cov.oci_labeled_pct,
      asNumber(counts.container_images_exact_digest),
      imgTotal,
      asRecord(cov.oci_digests ?? cov.container_image_digests),
      ["oci_registry", "aws"],
      "Container image digests resolved",
    ),
    mk(
      "dependabot",
      "Dependabot Match",
      cov.dependabot_matched_pct,
      asNumber(counts.security_alerts_matched),
      asNumber(counts.security_alerts_total),
      asRecord(cov.dependabot ?? cov.security_alert_reconciliation),
      ["security_alert"],
      "GitHub Dependabot alert reconciliation",
    ),
    mk(
      "iac",
      "IaC Ownership",
      cov.iac_owned_pct,
      asNumber(counts.cloud_resources_iac_owned),
      asNumber(counts.cloud_resources_total),
      asRecord(cov.iac_ownership ?? cov.cloud_resource_iac_ownership),
      ["terraform_state", "ci_cd_run", "git"],
      "Cloud resources linked to Terraform/Git",
    ),
    mk(
      "sbom",
      "SBOM Coverage",
      cov.sbom_coverage_pct,
      asNumber(counts.sbom_attached),
      imgTotal,
      asRecord(cov.sbom ?? cov.image_sbom_coverage),
      ["sbom_attestation", "scanner_worker"],
      "Images with admitted SBOM packages",
    ),
    mk(
      "k8s",
      "K8s → Image",
      cov.k8s_workload_linked_pct,
      asNumber(counts.k8s_workloads_linked),
      asNumber(counts.k8s_workloads_total),
      asRecord(cov.k8s_to_image ?? cov.workload_image_correlation),
      ["kubernetes_live", "oci_registry"],
      "Live pods joined to container digests",
    ),
  ];
}

export function mergeCollectorsAndReadiness(
  collectorsRaw: unknown,
  readinessRaw: unknown,
): readonly CollectorFleetRow[] {
  const colList = asArray(asRecord(collectorsRaw).collectors ?? collectorsRaw);
  const rdList = asArray(asRecord(readinessRaw).readiness ?? readinessRaw);
  const rdById = new Map<string, JsonMap>();
  for (const item of rdList) {
    const r = asRecord(item);
    const id = asString(r.instance_id);
    if (id) rdById.set(id, r);
  }

  const rows: CollectorFleetRow[] = colList.map((item) => {
    const c = asRecord(item);
    const id = asString(c.instance_id);
    const rd = rdById.get(id) ?? {};
    const health = asString(c.health || rd.health || "unknown");
    const promo = asString(
      rd.promotion_state ||
        (health === "degraded" ? "failed" : health === "disabled" ? "disabled" : "partial"),
    );
    const blockers = asStringList(rd.blockers);
    const detail = asString(c.detail);
    return {
      instance_id: id,
      collector_kind: asString(c.collector_kind || rd.collector_kind || "unknown"),
      display_name: asString(rd.display_name || c.display_name || id),
      health,
      promotion_state: promo,
      reducer_readback: asString(rd.reducer_readback || "unavailable"),
      claim_state: asString(rd.claim_state || c.runtime_mode || "unknown"),
      observation_count: asNumber(c.observation_count ?? rd.observation_count, 0),
      last_observed_at: asString(c.last_observed_at || rd.last_proof_at) || undefined,
      detail: detail || undefined,
      blockers: blockers.length > 0 ? blockers : detail && health === "degraded" ? [detail] : [],
      recommended_next_action: asString(rd.recommended_next_action) || undefined,
      telemetry_handles: asStringList(rd.telemetry_handles),
    };
  });

  // Also include unconfigured families from readiness (instance_id == null).
  for (const item of rdList) {
    const r = asRecord(item);
    if (!asString(r.instance_id)) {
      const kind = asString(r.collector_kind || "unknown");
      rows.push({
        instance_id: `${kind} (unconfigured)`,
        collector_kind: kind,
        display_name: asString(r.display_name || kind),
        health: "unconfigured",
        promotion_state: asString(r.promotion_state || "unsupported"),
        reducer_readback: asString(r.reducer_readback || "unavailable"),
        claim_state: asString(r.claim_state || "none"),
        observation_count: 0,
        blockers: asStringList(r.blockers),
        recommended_next_action: asString(r.recommended_next_action) || undefined,
        telemetry_handles: asStringList(r.telemetry_handles),
      });
    }
  }

  return rows;
}

export function normalizeReducerDomains(cpRaw: unknown): readonly ReducerDomainBacklogRow[] {
  const m = asRecord(cpRaw);
  return asArray(m.reducer_domains)
    .map((item) => {
      const d = asRecord(item);
      return {
        domain: asString(d.domain),
        outstanding: asNumber(d.outstanding),
        retrying: asNumber(d.retrying),
        in_flight: asNumber(d.in_flight),
        dead_letter: asNumber(d.dead_letter),
        oldest_age_seconds: asNumber(d.oldest_age),
      };
    })
    .filter((d) => d.outstanding > 0 || d.retrying > 0 || d.dead_letter > 0)
    .sort((a, b) => b.outstanding - a.outstanding || b.dead_letter - a.dead_letter);
}
