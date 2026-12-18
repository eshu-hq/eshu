// api/securityCommand.ts
// Live Eshu API loaders for all 6 Security Command Console views with graceful
// pre-Wave-2 fallback so every view works immediately against live clusters.

import { EshuApiHttpError, type EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";
import {
  cachedSecurityLoad,
  isRouteKnownUnavailable,
  markRouteUnavailable,
} from "./securityCommandCache";
import {
  asArray,
  asNumber,
  asRecord,
  asString,
  buildCorrelationBridges,
  collapseDelegatedAdminFindings,
  groupRuntimeDeclarations,
  mergeCollectorsAndReadiness,
  normalizeAndGroupToxicHosts,
  normalizeCloudflareRecords,
  normalizeCveCorrelation,
  normalizeDependabotRow,
  normalizeEolRuntimes,
  normalizeFindingRow,
  normalizeFindingsSummary,
  normalizeHostBlastRadius,
  normalizeReducerDomains,
  normalizeRemediationActions,
  normalizeRemediationResources,
  normalizeSecretFindings,
  normalizeSecurityGroups,
  severityRank,
  synthesizeRemediationResourcesFromFindings,
} from "./securityCommandNormalize";
import type {
  CloudflareEdgeSummary,
  CloudflareZoneDnsRecord,
  CveCorrelationDetail,
  CveInventoryRow,
  DependabotSummary,
  EolRuntimeRow,
  HostBlastRadiusResult,
  RemediationActionRow,
  RemediationResourceRow,
  SecretFindingRow,
  SecurityCountBucket,
  SecurityCoverageData,
  SecurityFindingsListResponse,
  SecurityFindingsSummary,
  SecurityGroupRow,
  ToxicHostRow,
} from "./securityCommandTypes";

function isWave2EndpointUnavailable(err: unknown): boolean {
  if (!(err instanceof EshuApiHttpError)) return false;
  if (err.status === 404 || err.status === 501) return true;
  // Older extracted eshu-api gateways return 503 backend_unavailable
  // ("local compute lane is not configured") for unmounted routes.
  return (
    err.status === 503 &&
    err.error?.code === "backend_unavailable" &&
    err.message.toLowerCase().includes("local compute lane")
  );
}

function isAuthError(err: unknown): boolean {
  return err instanceof EshuApiHttpError && (err.status === 401 || err.status === 403);
}

const SUPPLY_CHAIN_TIMEOUT_MS = 30_000;

async function getUnwrapped(
  client: EshuApiClient,
  path: string,
  timeoutMs?: number,
): Promise<{ readonly data: unknown }> {
  const env =
    timeoutMs !== undefined
      ? await client.get<unknown>(path, { timeoutMs })
      : await client.get<unknown>(path);
  if (env.error) throw new EshuEnvelopeError(env.error);
  return { data: env.data };
}

async function postUnwrapped(
  client: EshuApiClient,
  path: string,
  body: unknown,
): Promise<{ readonly data: unknown }> {
  const env = await client.post<unknown>(path, body);
  if (env.error) throw new EshuEnvelopeError(env.error);
  return { data: env.data };
}

// Runs parallel read legs so optional secondary legs can degrade when at least
// one leg succeeds, while propagating auth errors immediately and throwing if
// every leg fails (preventing silent zero states from being cached).
async function settleParallelOrThrow<T>(promises: readonly Promise<T>[]): Promise<(T | null)[]> {
  const settled = await Promise.allSettled(promises);
  let firstError: unknown = null;
  let fulfilledCount = 0;
  const out: (T | null)[] = settled.map((res) => {
    if (res.status === "fulfilled") {
      fulfilledCount += 1;
      return res.value;
    }
    if (isAuthError(res.reason)) {
      throw res.reason;
    }
    if (firstError === null) {
      firstError = res.reason;
    }
    return null;
  });
  if (fulfilledCount === 0 && firstError !== null) {
    throw firstError instanceof Error
      ? firstError
      : new Error(typeof firstError === "string" ? firstError : "Security API request failed");
  }
  return out;
}

// Runs bounded batches sequentially (max 2 concurrent per batch) so heavy
// supply-chain aggregate reads never saturate narrow backend read pools, while
// keeping partial-leg degradation and immediate auth-error propagation.
async function settleBatchedOrThrow<T>(
  batches: readonly (() => readonly Promise<T>[])[],
): Promise<(T | null)[]> {
  const out: (T | null)[] = [];
  let firstError: unknown = null;
  let fulfilledCount = 0;
  for (const startBatch of batches) {
    const settled = await Promise.allSettled(startBatch());
    for (const res of settled) {
      if (res.status === "fulfilled") {
        fulfilledCount += 1;
        out.push(res.value);
        continue;
      }
      if (isAuthError(res.reason)) throw res.reason;
      if (firstError === null) firstError = res.reason;
      out.push(null);
    }
  }
  if (fulfilledCount === 0 && firstError !== null) {
    throw firstError instanceof Error
      ? firstError
      : new Error(typeof firstError === "string" ? firstError : "Security API request failed");
  }
  return out;
}

export interface FindingsQueryOptions {
  readonly sourceTool?: string;
  readonly severity?: string;
  readonly accountId?: string;
  readonly since?: string;
  readonly sort?: "last_seen_desc" | "severity" | "event_count_desc";
  readonly findingType?: string;
  readonly query?: string;
  readonly dedupDelegatedAdmin?: boolean;
  readonly limit?: number;
}

export async function loadSecurityFindingsSummary(
  client: EshuApiClient,
  dedupDelegatedAdmin = true,
): Promise<SecurityFindingsSummary> {
  return cachedSecurityLoad(client, `findings-summary:${dedupDelegatedAdmin}`, async () => {
    const suffix = dedupDelegatedAdmin ? "&dedup_delegated_admin=true" : "";
    const [acctEnv, svcEnv, typeEnv] = await Promise.all([
      getUnwrapped(client, `/api/v0/security/findings/summary?group_by=account_id${suffix}`),
      getUnwrapped(
        client,
        `/api/v0/security/findings/summary?group_by=source_service${suffix}`,
      ).catch((err: unknown) => {
        if (isAuthError(err)) throw err;
        return null;
      }),
      getUnwrapped(
        client,
        `/api/v0/security/findings/summary?group_by=finding_type${suffix}`,
      ).catch((err: unknown) => {
        if (isAuthError(err)) throw err;
        return null;
      }),
    ]);
    return normalizeFindingsSummary(acctEnv.data, svcEnv?.data, typeEnv?.data);
  });
}

export async function loadSecurityFindings(
  client: EshuApiClient,
  opts: FindingsQueryOptions = {},
): Promise<SecurityFindingsListResponse> {
  const cacheKey = `findings:${JSON.stringify(opts)}`;
  return cachedSecurityLoad(client, cacheKey, async () => {
    const qs = new URLSearchParams();
    qs.set("limit", String(opts.limit ?? 200));
    if (opts.sourceTool && opts.sourceTool !== "all") {
      qs.set("source_service", opts.sourceTool);
    }
    if (opts.severity && opts.severity !== "all") {
      if (opts.severity === "MEDIUM_LOW") {
        // client-side filter handles combined MEDIUM + LOW bucket cleanly
      } else {
        qs.set("severity", opts.severity);
      }
    }
    if (opts.accountId && opts.accountId !== "all") qs.set("account_id", opts.accountId);
    if (opts.since) qs.set("since", opts.since);
    if (opts.sort) qs.set("sort", opts.sort);
    if (opts.findingType) {
      qs.set("finding_type", opts.findingType);
      // Pre-Wave-2 backends ignore finding_type; narrow server-side using
      // already-supported cve_id and source_service params so results aren't
      // pushed past the 200-row page cap.
      const cveMatch = opts.findingType.match(/CVE-\d{4}-\d{4,7}/i);
      if (cveMatch && !qs.has("cve_id")) {
        qs.set("cve_id", cveMatch[0].toUpperCase());
      }
      if (!qs.has("source_service")) {
        if (opts.findingType.startsWith("PACKAGE_VULNERABILITY")) {
          qs.set("source_service", "inspector2");
        } else if (opts.findingType.startsWith("Software and Configuration Checks")) {
          qs.set("source_service", "securityhub");
        } else if (opts.findingType.includes(":")) {
          qs.set("source_service", "guardduty");
        }
      }
    }
    if (opts.query?.trim()) qs.set("q", opts.query.trim());
    if (opts.dedupDelegatedAdmin ?? true) qs.set("dedup_delegated_admin", "true");

    const env = await getUnwrapped(client, `/api/v0/security/findings?${qs.toString()}`);
    const data = asRecord(env.data);
    let rows = asArray(data.findings).map(normalizeFindingRow);

    // Client-side resilience for pre-Wave-2 backends that ignore dedup/sort/q/since.
    let hidden = asNumber(data.deduplicated_count, 0);
    if (opts.dedupDelegatedAdmin ?? true) {
      const collapsed = collapseDelegatedAdminFindings(rows);
      rows = [...collapsed.findings];
      hidden = Math.max(hidden, collapsed.hiddenCount);
    }
    if (opts.severity === "MEDIUM_LOW") {
      rows = rows.filter((r) => r.severity === "MEDIUM" || r.severity === "LOW");
    } else if (opts.severity && opts.severity !== "all") {
      rows = rows.filter((r) => r.severity === opts.severity);
    }
    if (opts.since) {
      const cutoff = Date.parse(opts.since);
      if (Number.isFinite(cutoff)) {
        rows = rows.filter((r) => {
          const ts = Date.parse(r.last_seen ?? r.first_seen ?? "");
          return Number.isNaN(ts) || ts >= cutoff;
        });
      }
    }
    if (opts.findingType) {
      const ft = opts.findingType.toLowerCase();
      rows = rows.filter((r) => r.finding_type.toLowerCase().includes(ft));
    }
    if (opts.query?.trim()) {
      const needle = opts.query.trim().toLowerCase();
      rows = rows.filter((r) =>
        [
          r.title,
          r.finding_type,
          r.account_id,
          r.account_name ?? "",
          r.cve_id ?? "",
          ...r.affected_resources.map((a) => `${a.resource_id} ${a.name ?? ""}`),
        ]
          .join(" ")
          .toLowerCase()
          .includes(needle),
      );
    }

    const sortMode = opts.sort ?? "last_seen_desc";
    rows.sort((a, b) => {
      if (sortMode === "severity") {
        return (
          b.severity_rank - a.severity_rank || (b.last_seen ?? "").localeCompare(a.last_seen ?? "")
        );
      }
      if (sortMode === "event_count_desc") {
        return (b.event_count ?? 0) - (a.event_count ?? 0) || b.severity_rank - a.severity_rank;
      }
      return (
        (b.last_seen ?? "").localeCompare(a.last_seen ?? "") || b.severity_rank - a.severity_rank
      );
    });

    return {
      findings: rows,
      total: asNumber(data.total, rows.length),
      count: rows.length,
      truncated: Boolean(data.truncated),
      deduplicated_count: hidden,
    };
  });
}

export async function loadToxicHosts(
  client: EshuApiClient,
  accountId?: string,
): Promise<readonly ToxicHostRow[]> {
  return cachedSecurityLoad(client, `toxic-hosts:${accountId ?? "all"}`, async () => {
    const qs = new URLSearchParams({ limit: "100" });
    if (accountId && accountId !== "all") qs.set("account", accountId);
    const env = await getUnwrapped(client, `/api/v0/security/toxic-combinations?${qs.toString()}`);
    return normalizeAndGroupToxicHosts(env.data);
  });
}

export async function loadHostBlastRadius(
  client: EshuApiClient,
  hostId: string,
): Promise<HostBlastRadiusResult> {
  return cachedSecurityLoad(client, `host-blast:${hostId}`, async () => {
    const body = hostId.includes(":") ? { uid: hostId } : { instance_id: hostId };
    const env = await postUnwrapped(client, "/api/v0/impact/host-blast-radius", body);
    return normalizeHostBlastRadius(env.data, hostId);
  });
}

export interface RemediationWorkspaceData {
  readonly resources: readonly RemediationResourceRow[];
  readonly actions: readonly RemediationActionRow[];
  readonly summary: SecurityFindingsSummary;
  readonly synthesizedFallback: boolean;
}

export async function loadRemediationWorkspace(
  client: EshuApiClient,
): Promise<RemediationWorkspaceData> {
  return cachedSecurityLoad(client, "remediation-workspace", async () => {
    const [summary, actionsRes] = await Promise.all([
      loadSecurityFindingsSummary(client, true),
      getUnwrapped(client, "/api/v0/security/remediation/top-actions?limit=50")
        .then((e) => normalizeRemediationActions(e.data))
        .catch((err: unknown) => {
          if (isAuthError(err)) throw err;
          return [] as readonly RemediationActionRow[];
        }),
    ]);

    const buildFallback = async (): Promise<RemediationWorkspaceData> => {
      const [findingsRes, toxic] = await Promise.all([
        loadSecurityFindings(client, { limit: 200, dedupDelegatedAdmin: true }),
        loadToxicHosts(client).catch(() => [] as readonly ToxicHostRow[]),
      ]);
      return {
        resources: synthesizeRemediationResourcesFromFindings(findingsRes.findings, toxic),
        actions: actionsRes,
        summary,
        synthesizedFallback: true,
      };
    };

    if (isRouteKnownUnavailable(client, "wave2:remediation-resources")) {
      return buildFallback();
    }
    try {
      const resEnv = await getUnwrapped(client, "/api/v0/security/remediation/resources?limit=100");
      return {
        resources: normalizeRemediationResources(resEnv.data),
        actions: actionsRes,
        summary,
        synthesizedFallback: false,
      };
    } catch (err: unknown) {
      if (!isWave2EndpointUnavailable(err)) {
        throw err;
      }
      markRouteUnavailable(client, "wave2:remediation-resources");
      return buildFallback();
    }
  });
}

export interface SupplyChainWorkspaceData {
  readonly cveUnavailable?: boolean;
  readonly ecosystems: readonly SecurityCountBucket[];
  readonly cves: readonly CveInventoryRow[];
  readonly kevFindings: readonly CveInventoryRow[];
  readonly kevTruncated?: boolean;
  readonly kevUnavailable?: boolean;
}

export async function loadSupplyChainWorkspace(
  client: EshuApiClient,
  mode: "precise" | "comprehensive" = "precise",
  ecosystemFilter?: string,
): Promise<SupplyChainWorkspaceData> {
  return cachedSecurityLoad(client, `supply-chain:${mode}:${ecosystemFilter ?? ""}`, async () => {
    const profileParam = mode === "comprehensive" ? "&detection_profile=comprehensive" : "";
    const ecoParam = ecosystemFilter ? `&ecosystem=${encodeURIComponent(ecosystemFilter)}` : "";
    const [ecoEnv, cveEnv, kevCrit, kevHigh] = await settleBatchedOrThrow([
      () => [
        getUnwrapped(
          client,
          `/api/v0/supply-chain/impact/inventory?group_by=ecosystem&limit=20${profileParam}`,
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
        getUnwrapped(
          client,
          `/api/v0/supply-chain/impact/inventory?group_by=cve_id&limit=100${profileParam}${ecoParam}`,
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
      ],
      () => [
        getUnwrapped(
          client,
          "/api/v0/supply-chain/impact/findings?kev=true&severity=critical&limit=50",
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
        getUnwrapped(
          client,
          "/api/v0/supply-chain/impact/findings?kev=true&severity=high&limit=50",
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
      ],
    ]);

    const ecosystems: SecurityCountBucket[] = asArray(
      asRecord(ecoEnv?.data).buckets ??
        asRecord(ecoEnv?.data).groups ??
        asRecord(ecoEnv?.data).inventory,
    ).map((b) => {
      const m = asRecord(b);
      const key = asString(m.value || m.key || m.ecosystem || m.group_key || "unknown");
      return { key, label: key, count: asNumber(m.count ?? m.total) };
    });

    const kevSet = new Map<string, CveInventoryRow>();
    const kevCritRows = asArray(asRecord(kevCrit?.data).findings);
    const kevHighRows = asArray(asRecord(kevHigh?.data).findings);
    for (const rows of [kevCritRows, kevHighRows]) {
      for (const item of rows) {
        const f = asRecord(item);
        const id = asString(f.cve_id || f.advisory_id);
        if (!id) continue;
        const prev = kevSet.get(id);
        kevSet.set(id, {
          cve_id: id,
          severity: asString(f.severity || "CRITICAL").toUpperCase(),
          count: (prev?.count ?? 0) + 1,
          kev: true,
          package_name: asString(f.package_name || f.package_id) || prev?.package_name,
          ecosystem: asString(f.ecosystem) || prev?.ecosystem,
        });
      }
    }

    const cves: CveInventoryRow[] = asArray(
      asRecord(cveEnv?.data).buckets ??
        asRecord(cveEnv?.data).groups ??
        asRecord(cveEnv?.data).inventory,
    )
      .map((b) => {
        const m = asRecord(b);
        const id = asString(m.value || m.key || m.cve_id || m.group_key);
        const sevMap = asRecord(m.by_severity);
        const inferredSev =
          asNumber(sevMap.critical ?? sevMap.CRITICAL) > 0
            ? "CRITICAL"
            : asNumber(sevMap.high ?? sevMap.HIGH) > 0
              ? "HIGH"
              : asNumber(sevMap.medium ?? sevMap.MEDIUM) > 0
                ? "MEDIUM"
                : "LOW";
        const sev = asString(m.severity || m.max_severity || inferredSev).toUpperCase();
        return {
          cve_id: id,
          severity: sev,
          count: asNumber(m.count ?? m.total),
          kev: Boolean(m.kev) || kevSet.has(id),
          package_name: asString(m.package_name) || kevSet.get(id)?.package_name,
          ecosystem: asString(m.ecosystem) || ecosystemFilter || kevSet.get(id)?.ecosystem,
          repo_count: typeof m.repository_count === "number" ? m.repository_count : undefined,
        };
      })
      .filter((c) => c.cve_id.length > 0)
      .sort(
        (a, b) =>
          Number(b.kev) - Number(a.kev) ||
          severityRank(b.severity) - severityRank(a.severity) ||
          b.count - a.count,
      );

    return {
      cveUnavailable: cveEnv === null,
      ecosystems,
      cves,
      kevFindings: Array.from(kevSet.values()),
      kevTruncated: kevCritRows.length >= 50 || kevHighRows.length >= 50,
      kevUnavailable: kevCrit === null || kevHigh === null,
    };
  });
}

export async function loadCveCorrelation(
  client: EshuApiClient,
  cveId: string,
): Promise<CveCorrelationDetail> {
  return cachedSecurityLoad(client, `cve-corr:${cveId}`, async () => {
    const env = await getUnwrapped(
      client,
      `/api/v0/security/cve/${encodeURIComponent(cveId)}/correlation`,
    );
    return normalizeCveCorrelation(env.data, cveId);
  });
}

export async function loadDependabotReconciliations(
  client: EshuApiClient,
): Promise<DependabotSummary> {
  return cachedSecurityLoad(client, "dependabot-reconciliations", async () => {
    const [countEnv, provEnv, pkgEnv, repoEnv] = await settleBatchedOrThrow([
      () => [
        getUnwrapped(
          client,
          "/api/v0/supply-chain/security-alerts/reconciliations/count",
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
        getUnwrapped(
          client,
          "/api/v0/supply-chain/security-alerts/reconciliations/inventory?group_by=provider&limit=10",
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
      ],
      () => [
        getUnwrapped(
          client,
          "/api/v0/supply-chain/security-alerts/reconciliations/inventory?group_by=package_id&limit=25",
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
        getUnwrapped(
          client,
          "/api/v0/supply-chain/security-alerts/reconciliations/inventory?group_by=repository_id&limit=25",
          SUPPLY_CHAIN_TIMEOUT_MS,
        ),
      ],
    ]);

    const mapBuckets = (raw: unknown): SecurityCountBucket[] =>
      asArray(asRecord(raw).buckets ?? asRecord(raw).groups ?? asRecord(raw).inventory).map((b) => {
        const m = asRecord(b);
        const key = asString(m.value || m.key || m.group_key || m.package_id || m.repository_id);
        return {
          key,
          label: asString(
            m.label || m.repository_slug || m.package_name || key.split("/").pop() || key,
          ),
          count: asNumber(m.count ?? m.total),
        };
      });

    const providers = mapBuckets(provEnv?.data);
    const byRepo = mapBuckets(repoEnv?.data);
    const anchorQs = providers[0]?.key
      ? `provider=${encodeURIComponent(providers[0].key)}`
      : byRepo[0]?.key
        ? `repository_id=${encodeURIComponent(byRepo[0].key)}`
        : "provider=github_dependabot";

    const listEnv = await getUnwrapped(
      client,
      `/api/v0/supply-chain/security-alerts/reconciliations?${anchorQs}&limit=150`,
      SUPPLY_CHAIN_TIMEOUT_MS,
    ).catch((err: unknown) => {
      if (isAuthError(err)) throw err;
      return null;
    });

    const rows = asArray(
      asRecord(listEnv?.data).reconciliations ?? asRecord(listEnv?.data).items,
    ).map(normalizeDependabotRow);

    const countData = asRecord(countEnv?.data);
    const byStatus = asRecord(countData.by_reconciliation_status ?? countData.by_status);
    const matched = asNumber(
      byStatus.matched,
      rows.filter((r) => r.reconciliation_status === "matched").length,
    );
    const unmatched = asNumber(
      byStatus.unmatched,
      rows.filter((r) => r.reconciliation_status === "unmatched").length,
    );
    const total = asNumber(countData.total ?? countData.count, matched + unmatched || rows.length);
    const open = asNumber(
      asRecord(countData.by_provider_state).open,
      rows.filter((r) => r.provider_state === "open").length || total,
    );

    return {
      countUnavailable: countEnv === null,
      total,
      open,
      matched,
      unmatched,
      by_package: mapBuckets(pkgEnv?.data),
      by_repo: byRepo,
      rows,
    };
  });
}

export async function loadEolRuntimes(client: EshuApiClient): Promise<readonly EolRuntimeRow[]> {
  return cachedSecurityLoad(client, "eol-runtimes", async () => {
    try {
      const allItems: unknown[] = [];
      let cursor = "";
      const maxPages = 3;
      for (let page = 0; page < maxPages; page += 1) {
        const payload: Record<string, unknown> = { limit: 200 };
        if (cursor) payload.cursor = cursor;
        const env = await postUnwrapped(client, "/api/v0/runtime-declarations/query", payload);
        const m = asRecord(env.data);
        const items = asArray(m.declarations ?? m.results ?? m.items);
        allItems.push(...items);
        const nextCursor = asString(m.next_cursor);
        if (!m.truncated || !nextCursor || items.length === 0) break;
        cursor = nextCursor;
      }
      return groupRuntimeDeclarations(allItems);
    } catch (err: unknown) {
      if (isWave2EndpointUnavailable(err)) {
        return normalizeEolRuntimes([]);
      }
      throw err;
    }
  });
}

export async function loadSecurityGroups(
  client: EshuApiClient,
  riskFilter?: string,
): Promise<{ readonly groups: readonly SecurityGroupRow[]; readonly fallback: boolean }> {
  return cachedSecurityLoad(client, `security-groups:${riskFilter ?? "all"}`, async () => {
    const qs = new URLSearchParams({ limit: "100" });
    if (riskFilter && riskFilter !== "all") qs.set("risk", riskFilter);
    const loadFallback = async (): Promise<{
      readonly groups: readonly SecurityGroupRow[];
      readonly fallback: boolean;
    }> => {
      const env = await getUnwrapped(
        client,
        "/api/v0/cloud/resources?resource_type=aws_ec2_security_group&limit=100",
      );
      return { groups: normalizeSecurityGroups(env.data), fallback: true };
    };
    if (isRouteKnownUnavailable(client, "wave2:security-groups")) {
      return loadFallback();
    }
    try {
      const env = await getUnwrapped(
        client,
        `/api/v0/security/network/security-groups?${qs.toString()}`,
      );
      return { groups: normalizeSecurityGroups(env.data), fallback: false };
    } catch (err: unknown) {
      if (!isWave2EndpointUnavailable(err)) {
        throw err;
      }
      markRouteUnavailable(client, "wave2:security-groups");
      return loadFallback();
    }
  });
}

export async function loadCloudflareEdge(
  client: EshuApiClient,
): Promise<{ readonly summary: CloudflareEdgeSummary; readonly fallback: boolean }> {
  return cachedSecurityLoad(client, "cloudflare-edge", async () => {
    const loadFallback = async (): Promise<{
      readonly summary: CloudflareEdgeSummary;
      readonly fallback: boolean;
    }> => {
      const [countsEnv, dnsRich, dnsRes, zones, waf, access] = await settleParallelOrThrow([
        getUnwrapped(
          client,
          "/api/v0/cloud/resources/summary?provider=cloudflare&group_by=resource_type",
        ),
        getUnwrapped(client, "/api/v0/cloud/dns-records?provider=cloudflare&limit=100"),
        getUnwrapped(
          client,
          "/api/v0/cloud/resources?provider=cloudflare&resource_type=cloudflare_dns_record&limit=60",
        ),
        getUnwrapped(
          client,
          "/api/v0/cloud/resources?provider=cloudflare&resource_type=cloudflare_zone&limit=50",
        ),
        getUnwrapped(
          client,
          "/api/v0/cloud/resources?provider=cloudflare&resource_type=cloudflare_waf_ruleset&limit=50",
        ),
        getUnwrapped(
          client,
          "/api/v0/cloud/resources?provider=cloudflare&resource_type=cloudflare_access_app&limit=50",
        ),
      ]);
      const countByType = new Map<string, number>();
      for (const grp of asArray(asRecord(countsEnv?.data).groups)) {
        const gm = asRecord(grp);
        const k = asString(gm.key || gm.value);
        if (k) countByType.set(k, asNumber(gm.count));
      }
      const richByName = new Map<string, Record<string, unknown>>();
      const richDnsRecords = asArray(asRecord(dnsRich?.data).records).map((raw, idx) => {
        const r = asRecord(raw);
        const name = asString(r.record_name || r.normalized_record_name);
        if (name && !richByName.has(name.toLowerCase())) {
          richByName.set(name.toLowerCase(), r);
        }
        const targets = asArray(r.targets)
          .map((t) => asString(t))
          .filter(Boolean);
        return {
          uid: asString(r.record_uid || `cf-dns-${idx}`),
          resource_type: "cloudflare_dns_record",
          name: name || "—",
          zone_name: asString(r.hosted_zone_name) || undefined,
          dns_record_type: asString(r.record_type).toUpperCase() || undefined,
          targets,
          ttl: typeof r.ttl === "number" ? r.ttl : undefined,
          proxied: null as boolean | null,
          origin_bypass_state: "unknown" as const,
          matched_origin_uid: asString(r.target_cloud_resource_uid) || undefined,
        };
      });

      const cloudDns = normalizeCloudflareRecords(dnsRes?.data).map((rec) => {
        const rich = richByName.get(rec.name.toLowerCase());
        if (!rich) return rec;
        const targets = asArray(rich.targets)
          .map((t) => asString(t))
          .filter(Boolean);
        return {
          ...rec,
          zone_name: rec.zone_name ?? (asString(rich.hosted_zone_name) || undefined),
          dns_record_type: asString(rich.record_type).toUpperCase() || undefined,
          targets: targets.length > 0 ? targets : undefined,
          ttl: typeof rich.ttl === "number" ? rich.ttl : undefined,
          matched_origin_uid:
            rec.matched_origin_uid ?? (asString(rich.target_cloud_resource_uid) || undefined),
        };
      });

      const dnsFinal = cloudDns.length > 0 ? cloudDns : richDnsRecords;
      const records = [
        ...dnsFinal,
        ...normalizeCloudflareRecords(zones?.data),
        ...normalizeCloudflareRecords(waf?.data),
        ...normalizeCloudflareRecords(access?.data),
      ];
      return {
        fallback: true,
        summary: {
          dns_records:
            countByType.get("cloudflare_dns_record") ??
            asNumber(asRecord(dnsRes?.data).total ?? asRecord(dnsRes?.data).count, dnsFinal.length),
          zones:
            countByType.get("cloudflare_zone") ??
            asNumber(
              asRecord(zones?.data).total ?? asRecord(zones?.data).count,
              records.filter((r) => r.resource_type === "cloudflare_zone").length,
            ),
          waf_rulesets:
            countByType.get("cloudflare_waf_ruleset") ??
            asNumber(
              asRecord(waf?.data).total ?? asRecord(waf?.data).count,
              records.filter((r) => r.resource_type === "cloudflare_waf_ruleset").length,
            ),
          access_apps:
            countByType.get("cloudflare_access_app") ??
            asNumber(
              asRecord(access?.data).total ?? asRecord(access?.data).count,
              records.filter((r) => r.resource_type === "cloudflare_access_app").length,
            ),
          bypass_risk_count: records.filter((r) => r.origin_bypass_state === "bypass_risk").length,
          records,
        },
      };
    };

    if (isRouteKnownUnavailable(client, "wave2:cloudflare-edge")) {
      return loadFallback();
    }
    try {
      const env = await getUnwrapped(client, "/api/v0/security/edge/cloudflare?limit=100");
      const m = asRecord(env.data);
      const records = [
        ...normalizeCloudflareRecords(m.dns_records),
        ...normalizeCloudflareRecords(m.zones),
        ...normalizeCloudflareRecords(m.waf_rulesets),
        ...normalizeCloudflareRecords(m.access_apps),
        ...normalizeCloudflareRecords(m.records),
      ];
      const counts = asRecord(m.summary ?? m.counts);
      return {
        fallback: false,
        summary: {
          dns_records: asNumber(
            counts.total_dns_records ?? counts.dns_records,
            records.filter((r) => r.resource_type === "cloudflare_dns_record").length,
          ),
          zones: asNumber(
            counts.zones_count ?? counts.zones,
            records.filter((r) => r.resource_type === "cloudflare_zone").length,
          ),
          waf_rulesets: asNumber(
            counts.waf_rulesets_count ?? counts.waf_rulesets,
            records.filter((r) => r.resource_type === "cloudflare_waf_ruleset").length,
          ),
          access_apps: asNumber(
            counts.access_apps_count ?? counts.access_apps,
            records.filter((r) => r.resource_type === "cloudflare_access_app").length,
          ),
          bypass_risk_count: asNumber(
            counts.origin_bypass_risks ?? counts.bypass_risk_count,
            records.filter((r) => r.origin_bypass_state === "bypass_risk").length,
          ),
          records,
        },
      };
    } catch (err: unknown) {
      if (!isWave2EndpointUnavailable(err)) {
        throw err;
      }
      markRouteUnavailable(client, "wave2:cloudflare-edge");
      return loadFallback();
    }
  });
}

export async function loadCloudflareZoneDnsRecords(
  client: EshuApiClient,
  zoneName: string,
): Promise<{ readonly records: readonly CloudflareZoneDnsRecord[]; readonly truncated: boolean }> {
  const qs = new URLSearchParams({
    provider: "cloudflare",
    hosted_zone_name: zoneName,
    limit: "100",
  });
  const env = await getUnwrapped(client, `/api/v0/cloud/dns-records?${qs.toString()}`);
  const data = asRecord(env.data);
  const records: CloudflareZoneDnsRecord[] = asArray(data.records ?? data.items).map((raw, idx) => {
    const r = asRecord(raw);
    const targets = asArray(r.targets)
      .map((t) => asString(t))
      .filter(Boolean);
    return {
      record_uid: asString(r.record_uid || r.uid || `dns-${idx}`),
      hosted_zone_name: asString(r.hosted_zone_name || zoneName),
      record_name: asString(r.record_name || r.normalized_record_name || "—"),
      record_type: asString(r.record_type || "—").toUpperCase(),
      targets,
      ttl: typeof r.ttl === "number" ? r.ttl : undefined,
      target_cloud_resource_uid: asString(r.target_cloud_resource_uid) || undefined,
    };
  });
  return { records, truncated: Boolean(data.truncated) };
}

export async function loadCloudflareDnsRecordDetails(
  client: EshuApiClient,
  recordName: string,
): Promise<readonly CloudflareZoneDnsRecord[]> {
  const qs = new URLSearchParams({
    provider: "cloudflare",
    record_name: recordName,
    limit: "25",
  });
  const env = await getUnwrapped(client, `/api/v0/cloud/dns-records?${qs.toString()}`);
  const data = asRecord(env.data);
  return asArray(data.records ?? data.items).map((raw, idx) => {
    const r = asRecord(raw);
    const targets = asArray(r.targets)
      .map((t) => asString(t))
      .filter(Boolean);
    return {
      record_uid: asString(r.record_uid || r.uid || `dns-detail-${idx}`),
      hosted_zone_name: asString(r.hosted_zone_name || "—"),
      record_name: asString(r.record_name || r.normalized_record_name || recordName),
      record_type: asString(r.record_type || "—").toUpperCase(),
      targets,
      ttl: typeof r.ttl === "number" ? r.ttl : undefined,
      target_cloud_resource_uid: asString(r.target_cloud_resource_uid) || undefined,
    };
  });
}

export async function loadHardcodedSecrets(
  client: EshuApiClient,
): Promise<readonly SecretFindingRow[]> {
  return cachedSecurityLoad(client, "hardcoded-secrets", async () => {
    const env = await postUnwrapped(client, "/api/v0/code/security/secrets/investigate", {
      limit: 200,
    });
    return normalizeSecretFindings(env.data);
  });
}

export async function loadSecurityCoverage(client: EshuApiClient): Promise<SecurityCoverageData> {
  return cachedSecurityLoad(client, "security-coverage", async () => {
    const [postureEnv, collectorsRaw, readinessEnv, cpEnv] = await settleParallelOrThrow<unknown>([
      getUnwrapped(client, "/api/v0/security/posture"),
      client.getJson<unknown>("/api/v0/status/collectors"),
      getUnwrapped(client, "/api/v0/status/collector-readiness"),
      getUnwrapped(client, "/api/v0/status/operator-control-plane"),
    ]);

    const postureData = asRecord(postureEnv).data;
    const readinessData = asRecord(readinessEnv).data;
    const cpData = asRecord(cpEnv).data;

    const collectors = mergeCollectorsAndReadiness(
      asRecord(collectorsRaw).data ?? collectorsRaw,
      readinessData,
    );
    const configured = collectors.filter((c) => c.health !== "unconfigured");
    const healthCounts = {
      observed: configured.filter((c) => c.health === "observed").length,
      degraded: configured.filter((c) => c.health === "degraded").length,
      registered: configured.filter((c) => c.health === "registered").length,
      disabled: configured.filter((c) => c.health === "disabled").length,
      total: configured.length,
    };
    const promoCounts = {
      implemented: collectors.filter((c) => c.promotion_state === "implemented").length,
      partial: collectors.filter((c) => c.promotion_state === "partial").length,
      failed: collectors.filter((c) => c.promotion_state === "failed").length,
      stale: collectors.filter((c) => c.promotion_state === "stale").length,
      disabled: collectors.filter((c) => c.promotion_state === "disabled").length,
      unsupported: collectors.filter((c) => c.promotion_state === "unsupported").length,
      total: collectors.length,
    };

    const postureReady = asRecord(asRecord(postureData).collector_readiness);
    const postureDegraded = asNumber(postureReady.degraded, -1);
    const mismatch =
      postureDegraded >= 0 && postureDegraded !== healthCounts.degraded
        ? `/status/collectors reports ${healthCounts.observed} observed / ${healthCounts.degraded} degraded (rolling window), while /security/posture reports ${asNumber(postureReady.live)} live / ${postureDegraded} degraded (lifetime failures).`
        : undefined;

    const cp = asRecord(cpData);
    const queue = asRecord(cp.queue);
    const latestFail = asRecord(asRecord(cp.dead_letters).latest_failure);

    return {
      bridges: buildCorrelationBridges(postureData),
      collectors,
      health_counts: healthCounts,
      promotion_counts: promoCounts,
      posture_collector_mismatch: mismatch,
      reducer_domains: normalizeReducerDomains(cp),
      queue_outstanding: asNumber(queue.outstanding),
      queue_retrying: asNumber(queue.retrying),
      queue_dead_letter: asNumber(queue.dead_letter),
      latest_failure: asString(latestFail.domain)
        ? {
            at: asString(latestFail.at),
            domain: asString(latestFail.domain),
            failure_class: asString(latestFail.failure_class),
            scope_id: asString(latestFail.scope_id),
          }
        : undefined,
    };
  });
}
