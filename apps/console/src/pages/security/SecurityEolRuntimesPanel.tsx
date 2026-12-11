// pages/security/SecurityEolRuntimesPanel.tsx
// View 4c: Actionable EOL & runtime lifecycle declarations with affected
// repository + file:line drilldown and clear separation between pinned EOL
// cycles, security-only cycles, supported cycles, and unpinned/range specs.

import { useState } from "react";
import { Link } from "react-router";

import { handleRowKeyDown } from "./SecurityTriageTab";
import type { EolLifecycleStatus, EolRuntimeRow } from "../../api/securityCommandTypes";

export interface SecurityEolRuntimesPanelProps {
  readonly rows: readonly EolRuntimeRow[];
}

type EolStatusFilter = "actionable" | EolLifecycleStatus | "all";

function statusLabel(status: EolLifecycleStatus): string {
  switch (status) {
    case "eol":
      return "PAST EOL";
    case "support-ending":
      return "SECURITY-ONLY";
    case "supported":
      return "SUPPORTED";
    case "unpinned":
      return "UNPINNED / RANGE";
  }
}

function statusPillClass(status: EolLifecycleStatus): string {
  switch (status) {
    case "eol":
      return "sec-pill sec-pill-crit";
    case "support-ending":
      return "sec-pill sec-pill-high";
    case "supported":
      return "sec-pill sec-pill-ok";
    case "unpinned":
      return "sec-pill sec-pill-unk";
  }
}

function rowKey(row: EolRuntimeRow): string {
  return `${row.runtime}|${row.eol_status}|${row.version}`;
}

export function SecurityEolRuntimesPanel({
  rows,
}: SecurityEolRuntimesPanelProps): React.JSX.Element {
  const eolRows = rows.filter((r) => r.eol_status === "eol");
  const secOnlyRows = rows.filter((r) => r.eol_status === "support-ending");
  const unpinnedRows = rows.filter((r) => r.eol_status === "unpinned");
  const supportedRows = rows.filter((r) => r.eol_status === "supported");

  const hasActionable = eolRows.length + secOnlyRows.length > 0;
  const [statusFilter, setStatusFilter] = useState<EolStatusFilter>(
    hasActionable ? "actionable" : "all",
  );
  const [search, setSearch] = useState<string>("");
  const [selectedKey, setSelectedKey] = useState<string>("");

  const eolRepos = new Set(eolRows.flatMap((r) => r.sample_resources)).size;
  const secOnlyRepos = new Set(secOnlyRows.flatMap((r) => r.sample_resources)).size;
  const unpinnedRepos = new Set(unpinnedRows.flatMap((r) => r.sample_resources)).size;

  const filtered = rows.filter((row) => {
    if (statusFilter === "actionable") {
      if (row.eol_status !== "eol" && row.eol_status !== "support-ending") return false;
    } else if (statusFilter !== "all" && row.eol_status !== statusFilter) {
      return false;
    }
    if (search.trim()) {
      const needle = search.trim().toLowerCase();
      const hay = [
        row.runtime,
        row.version,
        row.spec_kind ?? "",
        row.reason ?? "",
        ...row.sample_resources,
        ...row.declarations.map((d) => `${d.repo_name} ${d.relative_path} ${d.raw_spec}`),
      ]
        .join(" ")
        .toLowerCase();
      if (!hay.includes(needle)) return false;
    }
    return true;
  });

  const selected = filtered.find((r) => rowKey(r) === selectedKey) ?? filtered[0] ?? null;

  return (
    <>
      <div className="sec-kpis">
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${statusFilter === "eol" ? "active" : ""}`}
          onClick={() => setStatusFilter((cur) => (cur === "eol" ? "actionable" : "eol"))}
        >
          <span className="sec-kpi-lbl">Past EOL (Upgrade Now)</span>
          <span className="sec-kpi-val" style={{ color: "var(--crit)" }}>
            {eolRows.length}
          </span>
          <span className="sec-kpi-sub">
            {eolRepos} affected {eolRepos === 1 ? "repo" : "repos"} · click to isolate
          </span>
        </button>

        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${statusFilter === "support-ending" ? "active" : ""}`}
          onClick={() =>
            setStatusFilter((cur) => (cur === "support-ending" ? "actionable" : "support-ending"))
          }
        >
          <span className="sec-kpi-lbl">Security-Only (Support Ended)</span>
          <span className="sec-kpi-val" style={{ color: "var(--high)" }}>
            {secOnlyRows.length}
          </span>
          <span className="sec-kpi-sub">
            {secOnlyRepos} affected {secOnlyRepos === 1 ? "repo" : "repos"} · plan upgrade
          </span>
        </button>

        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${statusFilter === "unpinned" ? "active" : ""}`}
          onClick={() => setStatusFilter((cur) => (cur === "unpinned" ? "actionable" : "unpinned"))}
        >
          <span className="sec-kpi-lbl">Unpinned / Range Constraints</span>
          <span className="sec-kpi-val">{unpinnedRows.length}</span>
          <span className="sec-kpi-sub">
            {unpinnedRepos} {unpinnedRepos === 1 ? "repo" : "repos"} · e.g. &gt;= 1.0, ~&gt; 0.14,
            CI vars
          </span>
        </button>

        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${statusFilter === "supported" ? "active" : ""}`}
          onClick={() =>
            setStatusFilter((cur) => (cur === "supported" ? "actionable" : "supported"))
          }
        >
          <span className="sec-kpi-lbl">Supported (Active)</span>
          <span className="sec-kpi-val" style={{ color: "var(--low)" }}>
            {supportedRows.length}
          </span>
          <span className="sec-kpi-sub">Within active upstream maintenance</span>
        </button>
      </div>

      <div className="sec-toolbar">
        <div className="sec-subtabs">
          {(
            [
              ["actionable", `Actionable (${eolRows.length + secOnlyRows.length})`],
              ["eol", `Past EOL (${eolRows.length})`],
              ["support-ending", `Security-Only (${secOnlyRows.length})`],
              ["unpinned", `Unpinned / Ranges (${unpinnedRows.length})`],
              ["supported", `Supported (${supportedRows.length})`],
              ["all", `All (${rows.length})`],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              className={`sec-chip ${statusFilter === id ? "active" : ""}`}
              onClick={() => setStatusFilter(id)}
            >
              {label}
            </button>
          ))}
        </div>

        <input
          type="search"
          className="sec-input"
          aria-label="Filter runtime declarations"
          placeholder="Filter runtime, version, repo, file…"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
      </div>

      {selected ? (
        <div className="sec-drawer" aria-label="Affected repositories and files">
          <div className="sec-panel-hd">
            <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
              <span className={statusPillClass(selected.eol_status)}>
                {statusLabel(selected.eol_status)}
              </span>
              <strong>
                {selected.runtime} <span className="mono">{selected.version}</span>
              </strong>
              {selected.eol_date ? (
                <span className="sec-muted mono">EOL {selected.eol_date}</span>
              ) : null}
              {selected.support_date ? (
                <span className="sec-muted mono">
                  · Active support ended {selected.support_date}
                </span>
              ) : null}
            </div>
            <button type="button" className="sec-chip" onClick={() => setSelectedKey("")}>
              Close detail
            </button>
          </div>

          {selected.reason ? <p className="sec-muted">{selected.reason}</p> : null}

          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <thead>
                <tr>
                  <th>Affected Repository</th>
                  <th>File &amp; Line</th>
                  <th>Declared Spec</th>
                  <th>Source &amp; Kind</th>
                </tr>
              </thead>
              <tbody>
                {selected.declarations.length === 0 ? (
                  <tr>
                    <td colSpan={4} className="sec-muted">
                      {selected.sample_resources.join(", ") ||
                        "No individual file locations returned."}
                    </td>
                  </tr>
                ) : (
                  selected.declarations.slice(0, 50).map((decl, idx) => (
                    <tr
                      key={`${decl.repo_id}-${decl.relative_path}-${decl.line_number ?? idx}-${idx}`}
                    >
                      <td className="mono" style={{ fontWeight: 700 }}>
                        {decl.repo_id ? (
                          <Link
                            className="sec-link"
                            to={`/repositories/${encodeURIComponent(decl.repo_id)}/source`}
                          >
                            {decl.repo_name} ↗
                          </Link>
                        ) : (
                          decl.repo_name
                        )}
                      </td>
                      <td className="mono">
                        {decl.relative_path}
                        {decl.line_number ? `:${decl.line_number}` : ""}
                      </td>
                      <td className="mono">{decl.raw_spec}</td>
                      <td className="mono sec-muted">
                        {decl.source_kind} · {decl.spec_kind}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
          {selected.declarations.length > 50 ? (
            <p className="sec-muted">
              Showing first 50 of {selected.declarations.length} declarations in this group.
            </p>
          ) : null}
        </div>
      ) : null}

      <div className="sec-tbl-wrap">
        <table className="sec-tbl">
          <thead>
            <tr>
              <th>Runtime</th>
              <th>Version / Constraint</th>
              <th>Lifecycle Status</th>
              <th>EOL Date</th>
              <th className="sec-num">Affected Repos</th>
              <th>Repositories (Click row to inspect files)</th>
            </tr>
          </thead>
          <tbody>
            {filtered.length === 0 ? (
              <tr>
                <td colSpan={6} className="sec-muted">
                  No runtime declarations match this filter.
                </td>
              </tr>
            ) : (
              filtered.map((item) => {
                const key = rowKey(item);
                const extraRepos = Math.max(0, item.sample_resources.length - 3);
                return (
                  <tr
                    key={key}
                    tabIndex={0}
                    aria-selected={selectedKey === key}
                    className={selectedKey === key ? "selected" : ""}
                    onClick={() => setSelectedKey((cur) => (cur === key ? "" : key))}
                    onKeyDown={(e) =>
                      handleRowKeyDown(e, () => setSelectedKey((cur) => (cur === key ? "" : key)))
                    }
                  >
                    <td style={{ fontWeight: 700 }}>{item.runtime}</td>
                    <td>
                      <div className="mono" style={{ fontWeight: 600 }}>
                        {item.version}
                      </div>
                      {item.spec_kind ? (
                        <div className="mono sec-muted" style={{ fontSize: "0.75rem" }}>
                          {item.spec_kind}
                        </div>
                      ) : null}
                    </td>
                    <td>
                      <span className={statusPillClass(item.eol_status)}>
                        {statusLabel(item.eol_status)}
                      </span>
                    </td>
                    <td className="mono">
                      <div>{item.eol_date ?? "—"}</div>
                      {item.support_date ? (
                        <div className="sec-muted" style={{ fontSize: "0.75rem" }}>
                          support ended {item.support_date}
                        </div>
                      ) : null}
                    </td>
                    <td className="mono sec-num">
                      <div style={{ fontWeight: 700 }}>{item.repo_count.toLocaleString()}</div>
                      <div className="sec-muted" style={{ fontSize: "0.75rem" }}>
                        {item.resource_count} {item.resource_count === 1 ? "file" : "files"}
                      </div>
                    </td>
                    <td className="mono">
                      {item.sample_resources.length > 0 ? (
                        <>
                          {item.sample_resources.slice(0, 3).join(", ")}
                          {extraRepos > 0 ? (
                            <span className="sec-muted"> +{extraRepos} more</span>
                          ) : null}
                        </>
                      ) : (
                        <span className="sec-muted">—</span>
                      )}
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>
    </>
  );
}
