// pages/CloudInventoryPanel.tsx
// Canonical Inventory tab of the Cloud workbench (#12705): reducer-owned
// source-state readback from GET /api/v0/cloud/inventory. It renders the full
// bounded page (no client-side truncation) and pages with the server's opaque
// next_cursor through the shared race-safe keyset pager. The inventory
// endpoint only filters by provider, account and management origin, so only
// those applied filters are forwarded.
import { Link } from "react-router";

import type { EshuApiClient } from "../api/client";
import { loadCloudInventory } from "../api/cloudInventory";
import type { CloudInventoryPage, CloudInventoryRow } from "../api/cloudInventory";
import { Badge, Panel, TruthChip, FreshDot } from "../components/atoms";
import { uiFresh, uiTruth } from "../console/types";
import { explorerPath } from "./cloud/cloudFamilies";
import { CloudLoading, CloudPagerBar } from "./cloud/CloudPagerBar";
import { useKeysetPager } from "./cloud/useKeysetPager";

const INVENTORY_LIMIT = 50;
const INVENTORY_PROVIDERS = new Set(["aws", "gcp", "azure", "cloudflare"]);
const COLLECTOR_PROVIDER_ALIASES: Readonly<Record<string, string>> = {
  aws_cloud: "aws",
  gcp_cloud: "gcp",
  azure_cloud: "azure",
};

interface ResolvedInventoryScope {
  readonly provider?: string;
  readonly accountId?: string;
  readonly projectId?: string;
  readonly subscriptionId?: string;
  readonly managementOrigin?: string;
  readonly note: string | null;
}

// resolveInventoryScope maps the shared Cloud workbench filters to the closed
// parameter contract enforced by go/internal/query/cloud_inventory_readback.go:
// provider must be aws|gcp|azure|cloudflare, and account aliases require the
// matching provider (account_id for aws/cloudflare, project_id for gcp,
// subscription_id for azure) so numeric account ids never collide across clouds.
export function resolveInventoryScope(
  rawProvider: string,
  rawAccountId: string,
  rawOrigin: string,
): ResolvedInventoryScope {
  const trimmedProvider = rawProvider.trim().toLowerCase();
  const normalizedProvider = COLLECTOR_PROVIDER_ALIASES[trimmedProvider] ?? trimmedProvider;
  const account = rawAccountId.trim();
  const origin = rawOrigin.trim().toLowerCase();
  const managementOrigin = origin || undefined;

  if (normalizedProvider !== "" && !INVENTORY_PROVIDERS.has(normalizedProvider)) {
    return {
      managementOrigin,
      note: `Provider filter "${rawProvider.trim()}" is not supported by canonical inventory (accepts aws, gcp, azure, or cloudflare), so provider and account filters were withheld.`,
    };
  }
  if (account !== "" && normalizedProvider === "") {
    return {
      managementOrigin,
      note: `Account filter "${account}" was withheld because canonical inventory requires a provider (aws, gcp, azure, or cloudflare) alongside an account selector. Set a provider filter to scope by account.`,
    };
  }
  const provider = normalizedProvider || undefined;
  if (account === "") {
    return { provider, managementOrigin, note: null };
  }
  if (normalizedProvider === "gcp") {
    return { provider, projectId: account, managementOrigin, note: null };
  }
  if (normalizedProvider === "azure") {
    return { provider, subscriptionId: account, managementOrigin, note: null };
  }
  return { provider, accountId: account, managementOrigin, note: null };
}

export function CloudInventoryPanel({
  accountId,
  client,
  provider,
  managementOrigin = "",
}: {
  readonly accountId: string;
  readonly client?: EshuApiClient;
  readonly provider: string;
  readonly managementOrigin?: string;
}): React.JSX.Element {
  const scope = resolveInventoryScope(provider, accountId, managementOrigin);
  const pager = useKeysetPager<string, CloudInventoryPage>({
    enabled: Boolean(client),
    scopeKey: [
      scope.provider ?? "",
      scope.accountId ?? "",
      scope.projectId ?? "",
      scope.subscriptionId ?? "",
      scope.managementOrigin ?? "",
    ].join("\u0000"),
    load: (cursor) =>
      loadCloudInventory(client as EshuApiClient, {
        accountId: scope.accountId,
        projectId: scope.projectId,
        subscriptionId: scope.subscriptionId,
        provider: scope.provider,
        managementOrigin: scope.managementOrigin,
        limit: INVENTORY_LIMIT,
        cursor: cursor ?? undefined,
      }),
    nextCursor: (page) => (page.truncated && page.nextCursor !== "" ? page.nextCursor : null),
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load cloud inventory",
  });
  const page = pager.page;
  const rows = page?.rows ?? [];
  const states = countBy(rows, (row) => row.sourceState || "unknown");
  const origins = countBy(rows, (row) => row.managementOrigin || "unknown");

  return (
    <div className="cloud-inventory">
      <Panel
        title="Canonical inventory"
        sub={
          page
            ? `${page.count} canonical identities${page.truncated ? " · more available" : ""}`
            : pager.loading
              ? "loading canonical identities"
              : "reducer-owned source-state readback"
        }
        action={
          page ? (
            <div className="row cloud-truth">
              <TruthChip level={uiTruth(page.truth.level)} />
              <FreshDot state={uiFresh(page.truth.freshness)} />
            </div>
          ) : null
        }
      >
        <p className="cloud-note">
          {scope.note ??
            "Filtered by provider, account and management origin only; other filters do not apply to the canonical inventory readback."}
        </p>
        {pager.error !== null ? (
          <p className="empty" style={{ textAlign: "left" }}>
            Canonical inventory unavailable: {pager.error}
          </p>
        ) : null}
        {pager.loading ? <CloudLoading label="Loading canonical cloud inventory..." /> : null}
        {rows.length > 0 ? (
          <>
            <div className="row cloud-badges">
              {states.map((state) => (
                <Badge key={`state:${state.key}`} tone={state.key === "exact" ? "teal" : "neutral"}>
                  {state.key} · {state.count}
                </Badge>
              ))}
              {origins.map((origin) => (
                <Badge key={`origin:${origin.key}`} tone="neutral">
                  {origin.key} · {origin.count}
                </Badge>
              ))}
            </div>
            <div className="table-scroll">
              <table className="tbl cloud-inventory-table">
                <thead>
                  <tr>
                    <th>Canonical identity</th>
                    <th>Resource type</th>
                    <th>Provider</th>
                    <th>Scope</th>
                    <th>Source state</th>
                    <th>Evidence</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => (
                    <tr key={row.cloudResourceUid}>
                      <td className="mono cloud-uid">
                        <Link to={explorerPath(row.cloudResourceUid)} title={row.cloudResourceUid}>
                          {row.cloudResourceUid}
                        </Link>
                      </td>
                      <td className="mono cloud-type">{row.resourceType || "—"}</td>
                      <td className="t-name">{row.provider || "—"}</td>
                      <td className="t-mut mono cloud-account">{row.scopeId || "—"}</td>
                      <td>
                        <Badge tone={row.sourceState === "exact" ? "teal" : "neutral"}>
                          {row.sourceState || "unknown"}
                        </Badge>
                      </td>
                      <td className="t-mut">{evidenceText(row)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        ) : null}
        {!pager.loading && pager.error === null && page !== null && rows.length === 0 ? (
          <p className="empty" style={{ textAlign: "left" }}>
            No canonical cloud inventory rows matched this scope.
          </p>
        ) : null}
      </Panel>
      <CloudPagerBar
        pager={pager}
        count={page?.count ?? null}
        more={page?.truncated ?? false}
        label="Canonical inventory"
      />
    </div>
  );
}

export default CloudInventoryPanel;

function evidenceText(row: CloudInventoryRow): string {
  const labels = [
    row.evidence.declared ? "declared" : "",
    row.evidence.applied ? "applied" : "",
    row.evidence.observed ? "observed" : "",
  ].filter(Boolean);
  return labels.length > 0 ? labels.join(" · ") : "none";
}

function countBy(
  rows: readonly CloudInventoryRow[],
  key: (row: CloudInventoryRow) => string,
): readonly { readonly key: string; readonly count: number }[] {
  const counts = new Map<string, number>();
  for (const row of rows) {
    const group = key(row);
    counts.set(group, (counts.get(group) ?? 0) + 1);
  }
  return [...counts.entries()]
    .map(([k, count]) => ({ key: k, count }))
    .sort((a, b) => b.count - a.count || a.key.localeCompare(b.key));
}
