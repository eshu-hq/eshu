// pages/catalog/CatalogInventoryTab.tsx
// Tab 1 (Catalog): fast server-paginated inventory from GET /api/v0/catalog
// (default limit=50, offset-paged up to Go's 10000 cap) when an API client is
// wired, with seamless fallback to the console snapshot model when rendered
// standalone. Preserves the overflow ownership contract (.catalog-panel /
// .catalog-table-scroll / .catalog-table).

import { useState } from "react";
import { useInRouterContext } from "react-router";

import { CatalogCardGrid, isUnlinkedService } from "./CatalogCardGrid";
import { CatalogInventoryTable, type ManifestColumn } from "./CatalogInventoryTable";
import { parseNonNegativeOffset, parsePositiveLimit } from "./catalogTabState";
import { loadCatalogInventoryPage } from "../../api/catalogWorkbench";
import type { EshuApiClient } from "../../api/client";
import { AsyncStateGuard } from "../../components/AsyncStateGuard";
import { Panel } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import type { ConsoleModel, ServiceRow } from "../../console/types";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

const INVENTORY_LIMIT_OPTIONS: readonly number[] = [25, 50, 100, 200];
const SNAPSHOT_PAGE_SIZE = 50;

const MANIFEST_COLUMNS: readonly ManifestColumn[] = [
  { key: "tier", label: "Tier" },
  { key: "category", label: "Category" },
  { key: "domain", label: "Domain" },
  { key: "language", label: "Language" },
];

type CatalogFilter = "all" | "services" | "jobs" | "unlinked";
type CatalogViewMode = "table" | "cards";

const FILTERS: readonly { readonly key: CatalogFilter; readonly label: string }[] = [
  { key: "all", label: "All" },
  { key: "services", label: "Services" },
  { key: "jobs", label: "Jobs & Workers" },
  { key: "unlinked", label: "Unlinked" },
];

function matchesFilter(s: ServiceRow, filter: CatalogFilter): boolean {
  const kind = s.kind.toLowerCase();
  if (filter === "services") return kind === "service";
  if (filter === "jobs") return kind.includes("job") || kind.includes("worker");
  if (filter === "unlinked") return isUnlinkedService(s);
  return true;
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
  const [viewMode, setViewMode] = useState<CatalogViewMode>("table");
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
  const unlinked = sourceServices.filter(isUnlinkedService).length;
  const serviceCount = sourceServices.filter((s) => matchesFilter(s, "services")).length;
  const jobsCount = sourceServices.filter((s) => matchesFilter(s, "jobs")).length;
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

  const inventoryView =
    viewMode === "cards" ? (
      <CatalogCardGrid
        findings={model.findings}
        inRouter={inRouter}
        onOpenService={onOpenService}
        rows={visibleRows}
      />
    ) : (
      <CatalogInventoryTable
        findings={model.findings}
        inRouter={inRouter}
        manifestColumns={manifestColumns}
        onOpenService={onOpenService}
        totalFilteredCount={rows.length}
        visibleRows={visibleRows}
      />
    );

  return (
    <div className="catalog-wb-body">
      <StudioBentoStrip
        ariaLabel="Catalog inventory posture"
        tiles={[
          {
            active: filter === "all",
            id: "inv-all",
            kicker: "Indexed entries",
            onSelect: () => {
              setFilter("all");
              setSnapshotPage(0);
            },
            sub: `${fmt(serviceCount)} services · ${fmt(jobsCount)} jobs`,
            tone: "teal",
            value:
              (useServerPaging && pageData?.workloadsTruncated) || snapshotTruncated
                ? `${fmt(sourceServices.length)}+`
                : fmt(sourceServices.length),
          },
          {
            active: filter === "services",
            id: "inv-services",
            kicker: "Services",
            onSelect: () => {
              setFilter("services");
              setSnapshotPage(0);
            },
            sub: "runnable service entities",
            tone: "teal",
            value: fmt(serviceCount),
          },
          {
            active: filter === "jobs",
            id: "inv-jobs",
            kicker: "Jobs & Workers",
            onSelect: () => {
              setFilter("jobs");
              setSnapshotPage(0);
            },
            sub: "async workers & crons",
            tone: "violet",
            value: fmt(jobsCount),
          },
          {
            active: filter === "unlinked",
            id: "inv-unlinked",
            kicker: "Ownership gaps",
            onSelect: () => {
              setFilter("unlinked");
              setSnapshotPage(0);
            },
            sub: unlinked > 0 ? "missing repository link" : "all entries repo-linked",
            tone: unlinked > 0 ? "ember" : "teal",
            value: fmt(unlinked),
          },
        ]}
      />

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
            <div aria-label="Catalog layout" className="seg" role="group">
              <button
                aria-pressed={viewMode === "table"}
                className={viewMode === "table" ? "active" : undefined}
                onClick={() => setViewMode("table")}
                type="button"
              >
                Table
              </button>
              <button
                aria-pressed={viewMode === "cards"}
                className={viewMode === "cards" ? "active" : undefined}
                onClick={() => setViewMode("cards")}
                type="button"
              >
                Cards
              </button>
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
            {!pageRes.loading && !pageRes.error ? inventoryView : null}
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
            {inventoryView}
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
    </div>
  );
}
