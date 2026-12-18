// api/securityCommandSupplyChain.ts
// Supply-chain CVE/KEV workspace, CVE correlation, and Dependabot reconciliation
// loaders for Security Command Tab 4, using a bounded concurrency-2 worker pool
// and a 30s per-leg timeout so heavy aggregate reads do not saturate narrow
// backend findings read pools or head-of-line block faster independent legs.

import { EshuApiHttpError, type EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";
import { cachedSecurityLoad } from "./securityCommandCache";
import {
  asArray,
  asNumber,
  asRecord,
  asString,
  normalizeCveCorrelation,
  normalizeDependabotRow,
  severityRank,
} from "./securityCommandNormalize";
import type {
  CveCorrelationDetail,
  CveInventoryRow,
  DependabotSummary,
  SecurityCountBucket,
} from "./securityCommandTypes";

export const SUPPLY_CHAIN_TIMEOUT_MS = 30_000;

function isAuthError(err: unknown): err is EshuApiHttpError {
  return err instanceof EshuApiHttpError && (err.status === 401 || err.status === 403);
}

async function getUnwrapped(
  client: EshuApiClient,
  path: string,
  timeoutMs: number = SUPPLY_CHAIN_TIMEOUT_MS,
): Promise<{ readonly data: unknown }> {
  const env = await client.get<unknown>(path, { timeoutMs });
  if (env.error) throw new EshuEnvelopeError(env.error);
  return { data: env.data };
}

// Runs independent tasks through a bounded worker pool (max 2 in-flight) so
// heavy supply-chain aggregate reads never saturate narrow backend read pools
// and faster legs start immediately without head-of-line blocking, while
// keeping partial-leg degradation and auth-error propagation.
async function settleBoundedOrThrow<T>(
  tasks: readonly (() => Promise<T>)[],
  maxConcurrent = 2,
): Promise<(T | null)[]> {
  const out: (T | null)[] = new Array<T | null>(tasks.length).fill(null);
  const state: {
    authError: EshuApiHttpError | null;
    firstError: unknown;
    fulfilledCount: number;
    nextIndex: number;
  } = {
    authError: null,
    firstError: null,
    fulfilledCount: 0,
    nextIndex: 0,
  };

  async function runWorker(): Promise<void> {
    while (state.nextIndex < tasks.length && state.authError === null) {
      const idx = state.nextIndex;
      state.nextIndex += 1;
      try {
        out[idx] = await tasks[idx]();
        state.fulfilledCount += 1;
      } catch (err: unknown) {
        if (isAuthError(err)) {
          if (state.authError === null) state.authError = err;
          return;
        }
        if (state.firstError === null) state.firstError = err;
      }
    }
  }

  const workerCount = Math.min(Math.max(1, maxConcurrent), tasks.length);
  await Promise.all(Array.from({ length: workerCount }, () => runWorker()));
  if (state.authError !== null) throw state.authError;
  if (state.fulfilledCount === 0 && state.firstError !== null) {
    throw state.firstError instanceof Error
      ? state.firstError
      : new Error(
          typeof state.firstError === "string" ? state.firstError : "Security API request failed",
        );
  }
  return out;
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
    const [ecoEnv, cveEnv, kevCrit, kevHigh] = await settleBoundedOrThrow([
      () =>
        getUnwrapped(
          client,
          `/api/v0/supply-chain/impact/inventory?group_by=ecosystem&limit=20${profileParam}`,
        ),
      () =>
        getUnwrapped(
          client,
          `/api/v0/supply-chain/impact/inventory?group_by=cve_id&limit=100${profileParam}${ecoParam}`,
        ),
      () =>
        getUnwrapped(
          client,
          "/api/v0/supply-chain/impact/findings?kev=true&severity=critical&limit=50",
        ),
      () =>
        getUnwrapped(
          client,
          "/api/v0/supply-chain/impact/findings?kev=true&severity=high&limit=50",
        ),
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
    const [countEnv, provEnv, pkgEnv, repoEnv] = await settleBoundedOrThrow([
      () => getUnwrapped(client, "/api/v0/supply-chain/security-alerts/reconciliations/count"),
      () =>
        getUnwrapped(
          client,
          "/api/v0/supply-chain/security-alerts/reconciliations/inventory?group_by=provider&limit=10",
        ),
      () =>
        getUnwrapped(
          client,
          "/api/v0/supply-chain/security-alerts/reconciliations/inventory?group_by=package_id&limit=25",
        ),
      () =>
        getUnwrapped(
          client,
          "/api/v0/supply-chain/security-alerts/reconciliations/inventory?group_by=repository_id&limit=25",
        ),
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
