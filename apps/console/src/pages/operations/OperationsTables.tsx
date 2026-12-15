// pages/operations/OperationsTables.tsx
// Filterable collector heartbeat, domain backlog, and in-flight live activity
// tables rendered inside OperationsLiveBoard.
import { useMemo, useState } from "react";
import { Link } from "react-router";

import {
  humanizeAge,
  repoLabel,
  repositorySourceHref,
  type OperationsActivityRow,
  type OperationsBoard,
  type OperationsCollectorRow,
  type OperationsDomainBacklog,
} from "../../api/operationsBoard";
import { Badge, CollectorGlyph, FreshDot, Panel } from "../../components/atoms";
import { fmt } from "../../console/types";

const STATUS_TONE: Record<string, "teal" | "neutral" | "warn" | "crit"> = {
  running: "teal",
  claimed: "neutral",
  retrying: "warn",
  failed: "crit",
  dead_letter: "crit",
};

const DEFAULT_ROW_LIMIT = 20;

export function CollectorHeartbeatTable({
  rows,
}: {
  readonly rows: readonly OperationsCollectorRow[];
}): React.JSX.Element {
  const [freshFilter, setFreshFilter] = useState<"all" | "fresh" | "lagging" | "stale">("all");
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);

  const counts = useMemo(() => {
    let fresh = 0;
    let lagging = 0;
    let stale = 0;
    for (const r of rows) {
      if (r.freshness === "fresh") fresh += 1;
      else if (r.freshness === "lagging") lagging += 1;
      else stale += 1;
    }
    return { fresh, lagging, stale };
  }, [rows]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return rows.filter((row) => {
      if (freshFilter !== "all" && row.freshness !== freshFilter) return false;
      if (needle === "") return true;
      return `${row.displayName} ${row.instanceId} ${row.kind} ${row.health} ${row.mode}`
        .toLowerCase()
        .includes(needle);
    });
  }, [freshFilter, query, rows]);

  const visible = showAll ? filtered : filtered.slice(0, DEFAULT_ROW_LIMIT);

  return (
    <Panel
      className="flush mt"
      title="Collector heartbeats"
      sub={`${filtered.length} of ${rows.length} reporting`}
      action={
        filtered.length > DEFAULT_ROW_LIMIT ? (
          <button className="btn-ghost" onClick={() => setShowAll((v) => !v)} type="button">
            {showAll ? `Show top ${DEFAULT_ROW_LIMIT}` : `Show all (${filtered.length})`}
          </button>
        ) : null
      }
    >
      {rows.length === 0 ? (
        <p className="empty">No collector heartbeats from this source.</p>
      ) : (
        <>
          <div className="ops-table-toolbar">
            <div className="ops-filter-pills" role="group" aria-label="Filter heartbeats">
              {(
                [
                  ["all", `All (${rows.length})`],
                  ["stale", `Stale (${counts.stale})`],
                  ["lagging", `Lagging (${counts.lagging})`],
                  ["fresh", `Fresh (${counts.fresh})`],
                ] as const
              ).map(([id, label]) => (
                <button
                  key={id}
                  type="button"
                  aria-pressed={freshFilter === id}
                  className={`ops-pill${freshFilter === id ? " active" : ""}`}
                  onClick={() => setFreshFilter(id)}
                >
                  {label}
                </button>
              ))}
            </div>
            <div className="searchbox compact">
              <input
                aria-label="Filter collector heartbeats"
                placeholder="Filter by collector or instance…"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
          </div>
          <div className="table-scroll" tabIndex={0}>
            <table className="tbl wide ops-collector-table">
              <thead>
                <tr>
                  <th>Collector &amp; Instance</th>
                  <th>Kind</th>
                  <th>Mode</th>
                  <th>Health</th>
                  <th>Heartbeat</th>
                </tr>
              </thead>
              <tbody>
                {visible.map((row) => {
                  const showInstance =
                    row.instanceId !== "" &&
                    row.instanceId.toLowerCase() !== row.displayName.toLowerCase();
                  return (
                    <tr key={row.instanceId}>
                      <td>
                        <span className="row" style={{ gap: 10 }}>
                          <CollectorGlyph kind={row.kind} />
                          <span className="ops-collector-identity">
                            <span style={{ fontWeight: 600 }}>{row.displayName}</span>
                            {showInstance ? (
                              <span className="ops-collector-instance mono">{row.instanceId}</span>
                            ) : null}
                          </span>
                        </span>
                      </td>
                      <td className="mono">{row.kind}</td>
                      <td className="mono">{row.mode}</td>
                      <td>{row.health}</td>
                      <td>
                        <FreshDot state={row.freshness} />
                      </td>
                    </tr>
                  );
                })}
                {visible.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="empty">
                      No collector heartbeats match the active filter.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Panel>
  );
}

// DomainBacklogTable (issue #5172) renders the server's already-sorted,
// already-bounded top-N reducer/projection domain backlog list.
export function DomainBacklogTable({
  rows,
}: {
  readonly rows: readonly OperationsDomainBacklog[];
}): React.JSX.Element {
  return (
    <Panel
      className="flush mt"
      title="Top domain backlogs"
      sub={`${rows.length} domain${rows.length === 1 ? "" : "s"}`}
    >
      {rows.length === 0 ? (
        <p className="empty">No outstanding domain backlog — pipeline idle</p>
      ) : (
        <div className="table-scroll" tabIndex={0}>
          <table className="tbl wide ops-domain-backlog-table">
            <thead>
              <tr>
                <th>Domain</th>
                <th className="num">Outstanding</th>
                <th className="num">Pending</th>
                <th className="num">In flight</th>
                <th className="num">Dead-letter</th>
                <th className="num">Failed</th>
                <th>Oldest</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row, i) => (
                <tr key={`${row.domain}-${i}`}>
                  <td className="mono">{row.domain}</td>
                  <td className="num mono">{fmt(row.outstanding)}</td>
                  <td className="num mono">{fmt(row.pending)}</td>
                  <td className="num mono">{fmt(row.inFlight)}</td>
                  <td className="num mono">{fmt(row.deadLetter)}</td>
                  <td className="num mono">{fmt(row.failed)}</td>
                  <td className="mono">{humanizeAge(row.oldestAgeSeconds)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}

export function LiveActivityTable({
  board,
}: {
  readonly board: OperationsBoard;
}): React.JSX.Element {
  const rows = board.liveActivity;
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (needle === "") return rows;
    return rows.filter((row) =>
      `${repoLabel(row)} ${row.stage} ${row.status} ${row.domain} ${row.leaseOwner ?? ""}`
        .toLowerCase()
        .includes(needle),
    );
  }, [query, rows]);
  const visible = showAll ? filtered : filtered.slice(0, DEFAULT_ROW_LIMIT);

  return (
    <Panel
      className="flush mt"
      title="Now processing"
      sub={`${filtered.length} of ${rows.length} in-flight work item${rows.length === 1 ? "" : "s"}${board.truncated ? " · truncated" : ""}`}
      action={
        rows.length > 0 ? (
          <div className="panel-action-stack">
            <div className="searchbox compact">
              <input
                aria-label="Filter in-flight work"
                placeholder="Filter repo, stage, domain…"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
            {filtered.length > DEFAULT_ROW_LIMIT ? (
              <button className="btn-ghost" onClick={() => setShowAll((v) => !v)} type="button">
                {showAll ? `Show top ${DEFAULT_ROW_LIMIT}` : `Show all (${filtered.length})`}
              </button>
            ) : null}
          </div>
        ) : null
      }
    >
      {rows.length === 0 ? (
        <p className="empty">No in-flight work — pipeline idle</p>
      ) : (
        <>
          <div className="table-scroll" tabIndex={0}>
            <table className="tbl wide ops-activity-table">
              <thead>
                <tr>
                  <th>Repo</th>
                  <th>Stage</th>
                  <th>Status</th>
                  <th>Domain</th>
                  <th>Worker</th>
                  <th className="num">Attempts</th>
                  <th>Age</th>
                </tr>
              </thead>
              <tbody>
                {visible.map((row) => (
                  <LiveActivityRowView key={row.workItemId} row={row} />
                ))}
                {visible.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="empty">
                      No in-flight work items match this filter.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
          {board.truncated ? (
            <p className="empty">
              Showing the first {board.limit} in-flight work items. More are outstanding.
            </p>
          ) : null}
        </>
      )}
    </Panel>
  );
}

function LiveActivityRowView({ row }: { readonly row: OperationsActivityRow }): React.JSX.Element {
  const repo = repoLabel(row);
  const repoTitle = row.sourceKey && row.sourceKey !== repo ? row.sourceKey : undefined;
  const isStale = row.generationState === "stale";
  const repoHref = repositorySourceHref(row);
  return (
    <tr className={isStale ? "ops-activity-row-stale" : undefined}>
      <td className="mono" title={repoTitle}>
        {repoHref ? <Link to={repoHref}>{repo}</Link> : repo}
      </td>
      <td className="mono">{row.stage}</td>
      <td>
        <Badge tone={STATUS_TONE[row.status] ?? "neutral"} dot>
          {row.status}
        </Badge>
        {isStale ? (
          <Badge tone="warn" dot>
            stale
          </Badge>
        ) : null}
      </td>
      <td className="mono">{row.domain}</td>
      <td className="mono">{row.leaseOwner ?? "—"}</td>
      <td className="num mono">{fmt(row.attemptCount)}</td>
      <td className="mono">{humanizeAge(row.ageSeconds)} ago</td>
    </tr>
  );
}
