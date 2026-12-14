// pages/serviceStory/ServiceStoryContextTab.tsx
// Tab 3 (Context & Instances): zero-useEffect loader over
// GET /api/v0/services/{name}/context (#12802). The route takes no paging
// parameters: Go cuts each list at 50 rows and reports pre-cut totals, so the
// tab pages 10/25/50 rows client-side and discloses the server cap.

import { ServiceStoryPager } from "./ServiceStoryPager";
import { LoadingState, ErrorBar, StateList, TruthLine } from "./ServiceStoryParts";
import { pageWindow, parseOffset, parsePageSize, withParams } from "./serviceStoryTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadServiceContextWorkbench,
  SERVICE_CONTEXT_SECTIONS,
  type ServiceContextSectionId,
  type ServiceContextWorkbench,
} from "../../api/serviceContextWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ServiceStoryContextTabProps {
  readonly client?: EshuApiClient;
  readonly onRetry: () => void;
  readonly reloadNonce: number;
  readonly searchParams: URLSearchParams;
  readonly serviceId?: string;
  readonly serviceName: string;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

function parseSection(raw: string | null): ServiceContextSectionId {
  return SERVICE_CONTEXT_SECTIONS.find((section) => section.id === raw)?.id ?? "instances";
}

function sectionLabel(id: ServiceContextSectionId): string {
  return SERVICE_CONTEXT_SECTIONS.find((entry) => entry.id === id)?.label ?? id;
}

// truncationNotice states which kind of cut happened. A list-cap cut ships the
// first serverRowCap rows and reports exact pre-cut totals; an upstream read
// bound (downstream_read_limit and the other enrichment bounds) means the
// lists and their counts are lower bounds. The two are never merged into one
// "totals are exact" claim.
function truncationNotice(data: ServiceContextWorkbench): readonly string[] {
  const notes: string[] = [];
  const exactListCap = data.listCapSections.filter(
    (id) => !data.upstreamBoundSections.includes(id),
  );
  const boundedListCap = data.listCapSections.filter((id) =>
    data.upstreamBoundSections.includes(id),
  );
  if (exactListCap.length > 0) {
    notes.push(
      `The server cut ${exactListCap.map(sectionLabel).join(", ")} at ${data.serverRowCap} rows each; those totals are the exact pre-cut counts.`,
    );
  }
  if (boundedListCap.length > 0) {
    notes.push(
      `The server cut ${boundedListCap.map(sectionLabel).join(", ")} at ${data.serverRowCap} rows each (counts remain lower bounds because an upstream read bound also fired).`,
    );
  }
  if (data.upstreamBoundReasons.length > 0) {
    const limit =
      data.downstreamReadLimit === null
        ? ""
        : ` (downstream read limit ${data.downstreamReadLimit} rows)`;
    const affected =
      data.upstreamBoundSections.length > 0
        ? `${data.upstreamBoundSections.map(sectionLabel).join(", ")} rows and counts`
        : "the affected rows and counts";
    notes.push(
      `An upstream read bound was hit${limit}: ${affected} are lower bounds, not complete totals.`,
    );
  }
  if (notes.length === 0) {
    notes.push("The server reported this context as truncated without naming a list.");
  }
  return notes;
}

export function ServiceStoryContextTab({
  client,
  onRetry,
  reloadNonce,
  searchParams,
  serviceId,
  serviceName,
  setSearchParams,
}: ServiceStoryContextTabProps): React.JSX.Element {
  const section = parseSection(searchParams.get("section"));
  const size = parsePageSize(searchParams.get("limit"));
  const offset = parseOffset(searchParams.get("offset"));

  // Only the service name and the reload nonce key the request: switching
  // section or page re-slices the rows already loaded and never refetches, and
  // Retry keeps the section and offset in the URL.
  const res = useAsyncResource(
    (signal) =>
      client === undefined
        ? Promise.reject(new Error("Eshu API client unavailable"))
        : loadServiceContextWorkbench(client, serviceName, { signal }, serviceId),
    [client, serviceId, serviceName, reloadNonce],
    {
      enabled: client !== undefined && serviceName.length > 0,
      fallbackError: "Failed to load the service context.",
      initialLoading: client !== undefined && serviceName.length > 0,
      resetDataOnReload: true,
    },
  );
  const data = res.data;

  function commit(updates: Readonly<Record<string, string | null>>): void {
    setSearchParams(withParams(searchParams, updates), { replace: true });
  }

  const rows = data?.rows[section] ?? [];
  const total = data?.counts[section] ?? 0;
  const win = pageWindow(rows.length, offset, size);
  const cut = data !== null && total > rows.length;
  const lowerBound = data?.upstreamBoundSections.includes(section) === true;

  return (
    <div className="seg-tab-body" data-testid="service-story-context-tab">
      {res.error !== null ? <ErrorBar onRetry={onRetry}>{res.error}</ErrorBar> : null}
      {res.loading && data === null && res.error === null ? (
        <LoadingState message="Loading service context…" />
      ) : null}

      {data !== null ? (
        <>
          <TruthLine truth={data.truth} />
          {data.truncated ? (
            <div className="seg-trunc" data-testid="service-story-context-trunc" role="status">
              {truncationNotice(data).join(" ")}
              {data.partialReasons.length > 0 ? ` Reasons: ${data.partialReasons.join(", ")}.` : ""}
            </div>
          ) : null}
          <div aria-label="Context sections" className="seg-lane-summary" role="group">
            {SERVICE_CONTEXT_SECTIONS.map((entry) => (
              <button
                aria-pressed={entry.id === section}
                className={entry.id === section ? "seg-chip active" : "seg-chip"}
                key={entry.id}
                onClick={() =>
                  commit({ offset: null, section: entry.id === "instances" ? null : entry.id })
                }
                type="button"
              >
                {entry.label} <Badge tone="neutral">{data.counts[entry.id]}</Badge>
              </button>
            ))}
          </div>

          <Panel
            className="flush"
            sub={
              cut
                ? `Showing ${rows.length} of ${lowerBound ? "at least " : ""}${total} (server cap ${data.serverRowCap} rows per list)`
                : lowerBound
                  ? `${total} rows (at least; upstream read bound hit)`
                  : `${total} rows`
            }
            title={
              SERVICE_CONTEXT_SECTIONS.find((entry) => entry.id === section)?.label ?? "Context"
            }
          >
            <div data-testid="service-story-context-list">
              <div className="table-scroll">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>Detail</th>
                      <th>Tags</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.slice(win.start, win.end).map((row) => (
                      <tr key={row.key}>
                        <td className="t-name">
                          <span className="mono">{row.title}</span>
                        </td>
                        <td>{row.detail || "—"}</td>
                        <td>
                          <div className="seg-tag-row">
                            {row.tags.map((tag) => (
                              <Badge key={tag} tone="violet">
                                {tag}
                              </Badge>
                            ))}
                          </div>
                        </td>
                      </tr>
                    ))}
                    {rows.length === 0 ? (
                      <tr>
                        <td className="empty" colSpan={3}>
                          No rows returned for this section.
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
              <ServiceStoryPager
                label="Service context"
                onOffset={(next) => commit({ offset: next > 0 ? String(next) : null })}
                window={win}
              />
              <div className="pager-row seg-pager">
                <label className="seg-filter-field seg-inline-field">
                  <span>Page size</span>
                  <select
                    aria-label="Context page size"
                    onChange={(e) =>
                      commit({
                        limit: e.target.value === "25" ? null : e.target.value,
                        offset: null,
                      })
                    }
                    value={size}
                  >
                    <option value={10}>10</option>
                    <option value={25}>25</option>
                    <option value={50}>50</option>
                  </select>
                </label>
              </div>
            </div>
          </Panel>
          <StateList title="Limitations" values={data.limitations} />
        </>
      ) : null}
    </div>
  );
}
