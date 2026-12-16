// pages/catalog/CatalogInventoryTab.tsx
// Tab 1 (Catalog): fast server-paginated inventory from GET /api/v0/catalog
// (default limit=50, offset-paged up to Go's 10000 cap) when an API client is
// wired, with seamless fallback to the console snapshot model when rendered
// standalone. Preserves the overflow ownership contract (.catalog-panel /
// .catalog-table-scroll / .catalog-table).

import { useState } from "react";
import { Link, useInRouterContext } from "react-router";

import { parseNonNegativeOffset, parsePositiveLimit } from "./catalogTabState";
import { loadCatalogInventoryPage } from "../../api/catalogWorkbench";
import type { EshuApiClient } from "../../api/client";
import { AsyncStateGuard } from "../../components/AsyncStateGuard";
import { Badge, FreshDot, Panel, TruthChip } from "../../components/atoms";
import type { ConsoleModel, FindingRow, ServiceRow, Severity } from "../../console/types";
import { fmt, SEVERITY_COLOR } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

const INVENTORY_LIMIT_OPTIONS: readonly number[] = [25, 50, 100, 200];
const SNAPSHOT_PAGE_SIZE = 50;

function severityBarCounts(
  name: string,
  findings: readonly FindingRow[],
): Partial<Record<Severity, number>> {
  const counts: Partial<Record<Severity, number>> = {};
  const lower = name.toLowerCase();
  for (const f of findings) {
    if (f.entity.toLowerCase() !== lower) continue;
    for (const label of f.labels ?? []) {
      const s = label.toLowerCase() as Severity;
      if (s in SEVERITY_COLOR) {
        counts[s] = (counts[s] ?? 0) + 1;
        break;
      }
    }
  }
  return counts;
}

function SeverityBar({
  counts,
}: {
  readonly counts: Partial<Record<Severity, number>>;
}): React.JSX.Element | null {
  const ORDER: Severity[] = ["critical", "high", "medium", "low", "info"];
  const segments = ORDER.filter((s) => (counts[s] ?? 0) > 0);
  if (segments.length === 0) return null;
  return (
    <span style={{ display: "inline-flex", gap: 3, alignItems: "center" }}>
      {segments.map((s) => (
        <span
          key={s}
          title={`${counts[s]} ${s}`}
          style={{
            display: "inline-flex",
            alignItems: "center",
            justifyContent: "center",
            minWidth: 18,
            height: 16,
            borderRadius: 4,
            padding: "0 4px",
            background: SEVERITY_COLOR[s],
            color: "#fff",
            fontSize: ".68rem",
            fontWeight: 700,
            lineHeight: 1,
          }}
        >
          {counts[s]}
        </span>
      ))}
    </span>
  );
}

function tierTone(tier: string | undefined): "crit" | "ember" | "neutral" | "violet" {
  if (!tier) return "neutral";
  const t = tier.toLowerCase();
  if (t === "tier-1" || t === "1") return "crit";
  if (t === "tier-2" || t === "2") return "ember";
  if (t === "library" || t === "lib") return "violet";
  return "neutral";
}

const MANIFEST_COLUMNS = [
  { key: "tier", label: "Tier" },
  { key: "category", label: "Category" },
  { key: "domain", label: "Domain" },
  { key: "language", label: "Language" },
] as const;

type CatalogFilter = "all" | "services" | "jobs" | "unlinked";

const FILTERS: readonly { readonly key: CatalogFilter; readonly label: string }[] = [
  { key: "all", label: "All" },
  { key: "services", label: "Services" },
  { key: "jobs", label: "Jobs & Workers" },
  { key: "unlinked", label: "Unlinked" },
];

function isUnlinked(s: ServiceRow): boolean {
  return s.ownershipStatus === "unlinked" || (!s.repo && !s.repoId);
}

function matchesFilter(s: ServiceRow, filter: CatalogFilter): boolean {
  const kind = s.kind.toLowerCase();
  if (filter === "services") return kind === "service";
  if (filter === "jobs") return kind.includes("job") || kind.includes("worker");
  if (filter === "unlinked") return isUnlinked(s);
  return true;
}

function RepositoryCell({
  service,
  inRouter,
}: {
  readonly service: ServiceRow;
  readonly inRouter: boolean;
}): React.JSX.Element {
  if (isUnlinked(service)) return <Badge tone="warn">Unlinked</Badge>;
  const label = service.repo || service.repoId || "";
  if (!service.repoId) {
    return (
      <span className="catalog-cell-value" title={label}>
        {label}
      </span>
    );
  }
  const href = `/repositories/${encodeURIComponent(service.repoId)}/source`;
  const linkProps = {
    className: "catalog-cell-value catalog-repository-link",
    title: label,
    onClick: (event: React.MouseEvent) => event.stopPropagation(),
  };
  return inRouter ? (
    <Link to={href} {...linkProps}>
      {label}
    </Link>
  ) : (
    <a href={href} {...linkProps}>
      {label}
    </a>
  );
}

export interface CatalogInventoryTabProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
  readonly searchParams?: URLSearchParams;
  readonly setSearchParams?: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

export function CatalogInventoryTab({
  client,
  model,
  onOpenService,
  searchParams,
  setSearchParams,
}: CatalogInventoryTabProps): React.JSX.Element {
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState<CatalogFilter>("all");
  const [snapshotPageState, setSnapshotPageState] = useState<{
    readonly page: number;
    readonly source: readonly ServiceRow[];
  }>({ page: 0, source: model.services });
  const [retryNonce, setRetryNonce] = useState(0);
  const inRouter = useInRouterContext();

  const hasExplicitPageParams = Boolean(searchParams?.has("limit") || searchParams?.has("offset"));
  const canServerPage = client !== undefined;
  const useServerPaging = canServerPage && hasExplicitPageParams;
  const limit = parsePositiveLimit(searchParams?.get("limit") ?? null, 50, 5000);
  const offset = parseNonNegativeOffset(searchParams?.get("offset") ?? null, 10000);

  const pageRes = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("API client unavailable."));
      return loadCatalogInventoryPage(client, { limit, offset }, { signal });
    },
    [client, limit, offset, retryNonce],
    {
      enabled: useServerPaging,
      fallbackError: "Failed to load catalog page.",
      initialLoading: useServerPaging,
      resetDataOnReload: true,
    },
  );

  function commitPaging(nextLimit: number, nextOffset: number): void {
    if (!setSearchParams) return;
    const next = new URLSearchParams(searchParams);
    next.set("limit", String(nextLimit));
    if (nextOffset > 0) next.set("offset", String(nextOffset));
    else next.delete("offset");
    setSearchParams(next, { replace: true });
  }

  function clearPaging(): void {
    if (!setSearchParams) return;
    const next = new URLSearchParams(searchParams);
    next.delete("limit");
    next.delete("offset");
    setSearchParams(next, { replace: true });
  }

  const pageData = useServerPaging ? (pageRes.data?.data ?? null) : null;
  const sourceServices = useServerPaging ? (pageData?.services ?? []) : model.services;

  const needle = q.toLowerCase();
  const rows = sourceServices.filter(
    (s) =>
      matchesFilter(s, filter) &&
      (needle === "" ||
        `${s.name} ${s.repo} ${s.kind} ${s.tier ?? ""} ${s.category ?? ""} ${s.domain ?? ""} ${s.language ?? ""}`
          .toLowerCase()
          .includes(needle)),
  );
  const currentSnapshotPage =
    snapshotPageState.source === sourceServices ? snapshotPageState.page : 0;
  const setSnapshotPage = (nextPage: number): void =>
    setSnapshotPageState({ page: nextPage, source: sourceServices });
  const totalSnapshotPages = Math.max(1, Math.ceil(rows.length / SNAPSHOT_PAGE_SIZE));
  const safeSnapshotPage = Math.min(currentSnapshotPage, totalSnapshotPages - 1);
  const useClientPaging = !useServerPaging && rows.length > SNAPSHOT_PAGE_SIZE;
  const snapshotStart = safeSnapshotPage * SNAPSHOT_PAGE_SIZE;
  const snapshotEnd = Math.min(rows.length, snapshotStart + SNAPSHOT_PAGE_SIZE);
  const visibleRows = useClientPaging ? rows.slice(snapshotStart, snapshotEnd) : rows;
  const manifestColumns = MANIFEST_COLUMNS.filter((column) =>
    sourceServices.some((s) => Boolean(s[column.key])),
  );
  const columnCount = manifestColumns.length + 8;
  const unlinked = sourceServices.filter(isUnlinked).length;
  const provenance = model.provenance.services ?? (model.source === "demo" ? "demo" : "loading");
  const pageNumber = Math.floor(offset / limit) + 1;
  const snapshotTruncated = !useServerPaging && model.serviceCatalogSummary?.truncated === true;
  const hasMore = useServerPaging
    ? pageData?.workloadsTruncated === true && pageData.nextOffset !== null
    : snapshotTruncated && canServerPage;
  const titleText =
    (useServerPaging && pageData?.workloadsTruncated) || snapshotTruncated
      ? `${fmt(rows.length)}+ entries`
      : `${fmt(rows.length)} entries`;
  const subText = useServerPaging
    ? model.source === "live"
      ? `live catalog · page ${pageNumber} (limit ${limit}, offset ${offset})`
      : `demo fixtures · page ${pageNumber} (limit ${limit}, offset ${offset})`
    : model.source === "live"
      ? "live catalog rows"
      : "demo fixtures";

  const tableContent = (
    <div aria-label="Catalog entries" className="catalog-table-scroll" role="region" tabIndex={0}>
      <table
        className={`tbl catalog-table${manifestColumns.length > 0 ? " catalog-table-manifest" : ""}`}
      >
        <colgroup>
          <col className="catalog-col-name" />
          <col className="catalog-col-kind" />
          {manifestColumns.map((column) => (
            <col key={column.key} className={`catalog-col-${column.key}`} />
          ))}
          <col className="catalog-col-repository" />
          <col className="catalog-col-environments" />
          <col className="catalog-col-instances" />
          <col className="catalog-col-findings" />
          <col className="catalog-col-truth" />
          <col className="catalog-col-freshness" />
        </colgroup>
        <thead>
          <tr>
            <th>Name</th>
            <th>Kind</th>
            {manifestColumns.map((column) => (
              <th key={column.key}>{column.label}</th>
            ))}
            <th>Repository</th>
            <th>Environments</th>
            <th>Instances</th>
            <th>Findings</th>
            <th>Truth</th>
            <th>Freshness</th>
          </tr>
        </thead>
        <tbody>
          {visibleRows.map((s) => {
            const sevCounts = severityBarCounts(s.name, model.findings);
            const envCount = s.environments.length;
            return (
              <tr key={s.id} onClick={() => onOpenService?.(s.name)} style={{ cursor: "pointer" }}>
                <td className="t-name">
                  <span className="catalog-cell-value" title={s.name}>
                    {s.name}
                  </span>
                </td>
                <td>
                  <Badge>{s.kind}</Badge>
                </td>
                {manifestColumns.map((column) =>
                  column.key === "tier" ? (
                    <td key={column.key}>
                      {s.tier ? (
                        <Badge tone={tierTone(s.tier)}>{s.tier}</Badge>
                      ) : (
                        <span className="t-mut">—</span>
                      )}
                    </td>
                  ) : (
                    <td key={column.key} className="t-mut catalog-cell-metadata">
                      {s[column.key] || "—"}
                    </td>
                  ),
                )}
                <td className="t-mut mono catalog-repository-cell">
                  <RepositoryCell service={s} inRouter={inRouter} />
                </td>
                <td className="t-mut">
                  {envCount > 0 ? (
                    <span title={s.environments.join(", ")}>
                      {`${envCount} ${envCount === 1 ? "env" : "envs"}`}
                    </span>
                  ) : (
                    "—"
                  )}
                </td>
                <td className="t-mut">{s.instanceCount ?? "—"}</td>
                <td>
                  <SeverityBar counts={sevCounts} />
                  {Object.keys(sevCounts).length === 0 ? <span className="t-mut">—</span> : null}
                </td>
                <td>
                  <TruthChip
                    level={
                      s.truth === "fallback"
                        ? "inferred"
                        : s.truth === "derived"
                          ? "derived"
                          : "exact"
                    }
                  />
                </td>
                <td>
                  <FreshDot
                    state={
                      s.freshness === "building"
                        ? "lagging"
                        : s.freshness === "stale" || s.freshness === "unavailable"
                          ? "stale"
                          : "fresh"
                    }
                  />
                </td>
              </tr>
            );
          })}
          {rows.length === 0 ? (
            <tr>
              <td colSpan={columnCount} className="empty">
                No catalog entries from this source.
              </td>
            </tr>
          ) : null}
        </tbody>
      </table>
    </div>
  );

  return (
    <Panel
      className="flush catalog-panel"
      title={titleText}
      sub={subText}
      action={
        <div className="catalog-toolbar">
          {unlinked > 0 ? (
            <span className="catalog-summary">
              {`${fmt(sourceServices.length - unlinked)} owned · ${fmt(unlinked)} unlinked`}
            </span>
          ) : null}
          <div aria-label="Catalog filters" className="seg" role="group">
            {FILTERS.map((f) => (
              <button
                key={f.key}
                aria-pressed={filter === f.key}
                className={filter === f.key ? "active" : undefined}
                onClick={() => {
                  setFilter(f.key);
                  setSnapshotPage(0);
                }}
                type="button"
              >
                {f.label}{" "}
                <span className="catalog-filter-count">
                  {fmt(sourceServices.filter((s) => matchesFilter(s, f.key)).length)}
                </span>
              </button>
            ))}
          </div>
          {canServerPage ? (
            <select
              aria-label="Catalog page size"
              className="catalog-page-size"
              onChange={(e) => {
                if (e.target.value === "") clearPaging();
                else commitPaging(parsePositiveLimit(e.target.value, 50, 5000), 0);
              }}
              value={hasExplicitPageParams ? String(limit) : ""}
            >
              <option value="">All loaded</option>
              {INVENTORY_LIMIT_OPTIONS.map((n) => (
                <option key={n} value={String(n)}>
                  {`${n} / page`}
                </option>
              ))}
            </select>
          ) : null}
          <div className="searchbox catalog-search">
            <input
              placeholder="Filter catalog…"
              value={q}
              onChange={(e) => {
                setQ(e.target.value);
                setSnapshotPage(0);
              }}
            />
          </div>
        </div>
      }
    >
      {useServerPaging ? (
        <>
          {pageRes.error ? (
            <div className="catalog-wb-error-pad">
              <div className="catalog-wb-error-bar" role="alert">
                <span>{pageRes.error}</span>
                <button
                  className="btn ghost"
                  onClick={() => setRetryNonce((n) => n + 1)}
                  type="button"
                >
                  Retry
                </button>
              </div>
            </div>
          ) : null}
          {pageRes.loading ? (
            <p className="inline-state" role="status">
              Loading catalog page…
            </p>
          ) : null}
          {!pageRes.loading && !pageRes.error ? tableContent : null}
          {offset > 0 || hasMore ? (
            <div className="catalog-wb-pager">
              <span className="t-mut">
                {`Page ${pageNumber} · offset ${offset} · ${rows.length} row${rows.length === 1 ? "" : "s"} on page${hasMore ? " (more available)" : ""}`}
              </span>
              <div className="catalog-wb-pager-actions">
                <button
                  className="btn ghost"
                  disabled={offset <= 0 || pageRes.loading}
                  onClick={() => commitPaging(limit, Math.max(0, offset - limit))}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn ghost"
                  disabled={!hasMore || pageRes.loading}
                  onClick={() => {
                    if (pageData?.nextOffset !== null && pageData?.nextOffset !== undefined) {
                      commitPaging(limit, pageData.nextOffset);
                    }
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            </div>
          ) : null}
        </>
      ) : (
        <AsyncStateGuard provenance={provenance} label="catalog">
          {tableContent}
          {useClientPaging || (snapshotTruncated && canServerPage) ? (
            <div className="catalog-wb-pager">
              <span className="t-mut">
                {useClientPaging
                  ? `Page ${safeSnapshotPage + 1} of ${totalSnapshotPages} · showing ${snapshotStart + 1}–${snapshotEnd} of ${fmt(rows.length)} entries${snapshotTruncated && canServerPage ? " (more available via server pagination)" : ""}`
                  : `Showing ${rows.length} loaded rows (more available via server pagination)`}
              </span>
              <div className="catalog-wb-pager-actions">
                {useClientPaging ? (
                  <>
                    <button
                      className="btn ghost"
                      disabled={safeSnapshotPage <= 0}
                      onClick={() => setSnapshotPage(Math.max(0, safeSnapshotPage - 1))}
                      type="button"
                    >
                      Previous
                    </button>
                    <button
                      className="btn ghost"
                      disabled={safeSnapshotPage + 1 >= totalSnapshotPages}
                      onClick={() =>
                        setSnapshotPage(Math.min(totalSnapshotPages - 1, safeSnapshotPage + 1))
                      }
                      type="button"
                    >
                      Next
                    </button>
                  </>
                ) : null}
                {snapshotTruncated && canServerPage ? (
                  <button className="btn ghost" onClick={() => commitPaging(50, 0)} type="button">
                    Browse paginated (50 / page)
                  </button>
                ) : null}
              </div>
            </div>
          ) : null}
        </AsyncStateGuard>
      )}
    </Panel>
  );
}
