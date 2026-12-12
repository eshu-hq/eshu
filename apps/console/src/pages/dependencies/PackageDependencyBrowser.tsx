// pages/dependencies/PackageDependencyBrowser.tsx
// Package Dependencies tab: the package-native dependency inventory. Forward
// lists what a package depends on; reverse lists who depends on it (reverse
// needs a package anchor). Bounded, keyset-paged, with honest empty and error
// states. The sanctioned async hook drops a stale first page after a direction
// or anchor switch; a monotonic request sequence does the same for load-more,
// and appended pages are deduplicated by edge id.
import { useRef, useState } from "react";

import { errorMessage, uiFresh, uiTruth } from "./dependencyTruth";
import type { EshuApiClient } from "../../api/client";
import type { DependencyPage, DependencyRow } from "../../api/eshuConsoleLive";
import { loadDependencies } from "../../api/eshuDependencies";
import { Badge, FreshDot, Panel, StatTile, TruthChip } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import "../liveInventory.css";

type Direction = "forward" | "reverse";
type Source = "loading" | "live" | "empty" | "unavailable";

interface Anchor {
  readonly pkg: string;
  readonly ecosystem: string;
}

// MoreState is the load-more extension of one first page (base): the latest
// page read, the deduplicated rows so far, and the in-flight/error state. When
// the first page is replaced, a stale extension no longer matches and is
// ignored, so no reset effect is needed.
interface MoreState {
  readonly base: DependencyPage;
  readonly page: DependencyPage;
  readonly rows: readonly DependencyRow[];
  readonly loading: boolean;
  readonly error: string;
}

const PAGE_LIMIT = 50;

// appendUniqueRows appends a page, skipping edges already loaded.
export function appendUniqueRows(
  prev: readonly DependencyRow[],
  next: readonly DependencyRow[],
): readonly DependencyRow[] {
  const seen = new Set(prev.map((row) => row.edgeId));
  const fresh = next.filter((row) => {
    if (seen.has(row.edgeId)) return false;
    seen.add(row.edgeId);
    return true;
  });
  return fresh.length === 0 ? prev : [...prev, ...fresh];
}

// dependencyEmptyMessage explains an empty result honestly for the active view.
export function dependencyEmptyMessage(direction: Direction, pkg: string): string {
  if (direction === "reverse") {
    return pkg === ""
      ? "Enter a package name to find its dependents."
      : `No packages depend on ${pkg} in the indexed package graph.`;
  }
  return pkg === ""
    ? "No package dependencies in the indexed package graph yet - requires the package registry collector."
    : `${pkg} has no recorded dependencies in the indexed package graph.`;
}

export default function PackageDependencyBrowser({
  client,
  sourceLabel = "live",
}: {
  readonly client?: EshuApiClient;
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [direction, setDirection] = useState<Direction>("forward");
  const [pkgInput, setPkgInput] = useState("");
  const [ecosystem, setEcosystem] = useState("");
  const [anchor, setAnchor] = useState<Anchor | null>(null);
  const [filter, setFilter] = useState("");
  const [more, setMore] = useState<MoreState | null>(null);

  const pkg = anchor?.pkg ?? "";
  // Reverse needs an anchor; the API would reject an anchorless request.
  const needsAnchor = direction === "reverse" && pkg === "";
  // The sanctioned hook drops a first-page response that lands after a
  // direction or anchor switch, or after unmount.
  const first = useAsyncResource(
    () =>
      loadDependencies(client as EshuApiClient, {
        direction,
        pkg: pkg || undefined,
        ecosystem: anchor?.ecosystem || undefined,
        limit: PAGE_LIMIT,
      }),
    [client, direction, anchor],
    {
      enabled: Boolean(client) && !needsAnchor,
      initialLoading: Boolean(client),
      resetDataOnReload: true,
      fallbackError: "failed",
    },
  );
  const base = first.data;
  // requestSeqRef numbers load-more requests and basePageRef holds the first
  // page they extend. A response is applied only while both still match, so a
  // stale page never lands on a newer direction, anchor, or load-more.
  const requestSeqRef = useRef(0);
  const basePageRef = useRef(base);
  basePageRef.current = base;
  const extra = more !== null && more.base === base ? more : null;
  const page = extra?.page ?? base;
  const rows = extra?.rows ?? base?.rows ?? [];
  const loadingMore = extra?.loading ?? false;
  const moreErr = extra?.error ?? "";

  const loadMore = (): void => {
    const cursor = page?.nextCursor;
    if (!client || !base || !page || !cursor || loadingMore) return;
    const seq = ++requestSeqRef.current;
    const current: MoreState = { base, page, rows, loading: false, error: "" };
    setMore({ ...current, loading: true });
    loadDependencies(client, {
      direction,
      pkg: pkg || undefined,
      ecosystem: anchor?.ecosystem || undefined,
      afterName: cursor.afterName,
      afterEdge: cursor.afterEdge,
      limit: PAGE_LIMIT,
    })
      .then((result) => {
        if (seq !== requestSeqRef.current || basePageRef.current !== base) return;
        setMore({ ...current, page: result, rows: appendUniqueRows(rows, result.rows) });
      })
      .catch((e: unknown) => {
        if (seq !== requestSeqRef.current || basePageRef.current !== base) return;
        setMore({ ...current, error: errorMessage(e) });
      });
  };

  const source: Source = !client
    ? "unavailable"
    : needsAnchor
      ? "empty"
      : first.loading || (!first.loaded && first.error === null)
        ? "loading"
        : first.error !== null
          ? "unavailable"
          : rows.length === 0
            ? "empty"
            : "live";
  const err = first.error ?? "";

  const lookUp = (name: string, eco: string): void => {
    setPkgInput(name);
    setEcosystem(eco);
    setFilter("");
    setAnchor({ pkg: name, ecosystem: eco });
  };

  const submit = (e: React.FormEvent): void => {
    e.preventDefault();
    lookUp(pkgInput.trim(), ecosystem.trim());
  };

  const needle = filter.toLowerCase();
  const visible = rows.filter(
    (r) =>
      needle === "" ||
      `${r.relatedPackage} ${r.relatedPackageId} ${r.anchorPackage} ${r.range} ${r.dependencyType}`
        .toLowerCase()
        .includes(needle),
  );
  const optionalCount = rows.filter((r) => r.optional).length;
  const relatedHeader = direction === "forward" ? "Depends on" : "Dependent";
  const anchorLabel = anchor?.pkg ? anchor.pkg : direction === "forward" ? "all packages" : "—";
  const sourceDisplay = source === "live" ? sourceLabel : source;

  return (
    <>
      <form className="evidence-toolbar" onSubmit={submit}>
        <div className="seg" role="group" aria-label="Direction">
          <button
            type="button"
            className={`btn-ghost${direction === "forward" ? " active" : ""}`}
            onClick={() => setDirection("forward")}
            aria-pressed={direction === "forward"}
          >
            Depends on
          </button>
          <button
            type="button"
            className={`btn-ghost${direction === "reverse" ? " active" : ""}`}
            onClick={() => setDirection("reverse")}
            aria-pressed={direction === "reverse"}
          >
            Dependents of
          </button>
        </div>
        <input
          className="popover-input mono"
          style={{ minWidth: 240 }}
          placeholder={
            direction === "reverse" ? "package name (required)" : "package name (optional)"
          }
          value={pkgInput}
          onChange={(e) => setPkgInput(e.target.value)}
          aria-label="Package name"
        />
        <input
          className="popover-input mono"
          style={{ minWidth: 120 }}
          placeholder="ecosystem"
          value={ecosystem}
          onChange={(e) => setEcosystem(e.target.value)}
          aria-label="Ecosystem"
        />
        <button type="submit" className="btn-ghost active">
          Look up
        </button>
      </form>

      <div className="grid g-4">
        <StatTile
          label="Edges"
          value={rows.length}
          color="var(--blue)"
          sub={page?.truncated ? "page truncated" : "complete page"}
        />
        <StatTile
          label="Direction"
          value={direction === "forward" ? "depends on" : "dependents of"}
          color="var(--teal)"
          sub={anchorLabel}
        />
        <StatTile
          label="Optional"
          value={optionalCount}
          color="var(--ember)"
          sub="optional edges"
        />
        <StatTile
          label="Source"
          value={sourceDisplay}
          color="var(--ember)"
          sub="package inventory"
        />
      </div>

      <div
        className="evidence-workbench evidence-workbench-rail mt"
        aria-label="Package graph workbench"
      >
        <Panel
          className="flush"
          title={direction === "forward" ? "Forward dependencies" : "Reverse dependents"}
          sub={sourceDisplay}
          action={
            <div className="panel-action-stack">
              {page?.truth ? <TruthChip level={uiTruth(page.truth.level)} /> : null}
              {page?.truth ? <FreshDot state={uiFresh(page.truth)} /> : null}
              <div className="searchbox compact">
                <input
                  placeholder="Filter rows…"
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  aria-label="Filter rows"
                />
              </div>
            </div>
          }
        >
          {source === "loading" ? (
            <div className="conn-state compact" role="status">
              <div className="conn-spinner" aria-hidden />
              <p>Loading dependencies...</p>
            </div>
          ) : (
            <div className="table-scroll" tabIndex={0}>
              <table className="tbl wide">
                <thead>
                  <tr>
                    <th>Anchor</th>
                    <th>Version</th>
                    <th>{relatedHeader}</th>
                    <th>Ecosystem</th>
                    <th>Range</th>
                    <th>Type</th>
                    <th>Optional</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((r) => (
                    <tr key={r.edgeId}>
                      <td className="t-name">
                        <PackageLink
                          name={r.anchorPackage}
                          onPick={() => lookUp(r.anchorPackage, r.ecosystem)}
                        />
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".76rem" }}>
                        {r.declaringVersion || "—"}
                      </td>
                      <td
                        className="t-name mono"
                        style={{ fontSize: ".82rem" }}
                        title={r.relatedPackageId}
                      >
                        <PackageLink
                          name={r.relatedPackage === "—" ? "" : r.relatedPackage}
                          onPick={() => lookUp(r.relatedPackage, r.ecosystem)}
                        />
                      </td>
                      <td className="t-mut" style={{ fontSize: ".78rem" }}>
                        {r.ecosystem || "—"}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".76rem" }}>
                        {r.range || "—"}
                      </td>
                      <td className="t-mut" style={{ fontSize: ".78rem" }}>
                        {r.dependencyType || "—"}
                      </td>
                      <td>
                        {r.optional ? (
                          <Badge tone="warn">optional</Badge>
                        ) : (
                          <span className="t-mut">no</span>
                        )}
                      </td>
                    </tr>
                  ))}
                  {visible.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="empty">
                        {err
                          ? `Failed to load: ${err}`
                          : dependencyEmptyMessage(direction, anchor?.pkg ?? "")}
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          )}
          {moreErr ? (
            <p className="empty" role="alert">
              Failed to load more: {moreErr}
            </p>
          ) : null}
          {page?.truncated && page.nextCursor ? (
            <div className="pager-row">
              <button type="button" className="btn-ghost" disabled={loadingMore} onClick={loadMore}>
                {loadingMore ? "Loading…" : "Load more"}
              </button>
            </div>
          ) : null}
        </Panel>
        <Panel title="Query context" sub="bounded package graph read">
          <dl className="surface-dl">
            <div>
              <dt>Anchor</dt>
              <dd className="mono">{anchorLabel}</dd>
            </div>
            <div>
              <dt>Rows loaded</dt>
              <dd>{rows.length}</dd>
            </div>
            <div>
              <dt>Filtered rows</dt>
              <dd>{visible.length}</dd>
            </div>
            <div>
              <dt>Page state</dt>
              <dd>{page?.truncated ? "truncated" : source}</dd>
            </div>
          </dl>
        </Panel>
      </div>
    </>
  );
}

// PackageLink renders a package name as a one-click lookup on that package.
function PackageLink({
  name,
  onPick,
}: {
  readonly name: string;
  readonly onPick: () => void;
}): React.JSX.Element {
  if (name === "") return <>—</>;
  return (
    <button type="button" className="link-btn mono" onClick={onPick} title={`Look up ${name}`}>
      {name}
    </button>
  );
}
