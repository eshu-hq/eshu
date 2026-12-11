// pages/CatalogPage.tsx
import { useState } from "react";
import { Link, useInRouterContext } from "react-router";

import { AsyncStateGuard } from "../components/AsyncStateGuard";
import { Panel, TruthChip, FreshDot, Badge } from "../components/atoms";
import type { ConsoleModel, FindingRow, ServiceRow, Severity } from "../console/types";
import { SEVERITY_COLOR } from "../console/types";
import "./catalogPage.css";

// severityBarCounts aggregates finding rows by severity for one service name.
// Findings are matched by entity name so the bar only covers findings whose
// entity string matches the service name exactly (case-insensitive). The bar
// is a UI-only computation from data already in the snapshot; no extra API
// call is issued.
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

// SeverityBar renders a compact stacked bar of finding counts per severity.
// Each segment is a coloured pill labelled with its count. Segments with zero
// count are omitted. Returns null when no counts exist so callers can render
// "—" instead.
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

// tierTone maps tier labels to Badge tone variants so tier-1 reads as critical
// (high-risk), tier-2 as ember (medium), tier-3 as neutral, and libraries as
// violet (supporting).
function tierTone(tier: string | undefined): "crit" | "ember" | "neutral" | "violet" {
  if (!tier) return "neutral";
  const t = tier.toLowerCase();
  if (t === "tier-1" || t === "1") return "crit";
  if (t === "tier-2" || t === "2") return "ember";
  if (t === "library" || t === "lib") return "violet";
  return "neutral";
}

// MANIFEST_COLUMNS are the service-catalog manifest fields. A live deployment
// with no correlated manifests leaves all of them blank, so each column is
// rendered only when at least one entry carries a value for it.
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

// isUnlinked reports a workload no repository owns: either the API said so or
// the row carries no repository reference at all.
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

// RepositoryCell links to the repository source page when the canonical repo
// id is known, shows the bare name when it is not, and flags workloads with no
// owning repository. The link stops propagation so it does not also open the
// service drawer through the row click handler.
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

export function CatalogPage({
  model,
  onOpenService,
}: {
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
}): React.JSX.Element {
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState<CatalogFilter>("all");
  const inRouter = useInRouterContext();
  const needle = q.toLowerCase();
  const rows = model.services.filter(
    (s) =>
      matchesFilter(s, filter) &&
      (needle === "" ||
        `${s.name} ${s.repo} ${s.kind} ${s.tier ?? ""} ${s.category ?? ""} ${s.domain ?? ""} ${s.language ?? ""}`
          .toLowerCase()
          .includes(needle)),
  );
  const manifestColumns = MANIFEST_COLUMNS.filter((column) =>
    model.services.some((s) => Boolean(s[column.key])),
  );
  const columnCount = manifestColumns.length + 8;
  const unlinked = model.services.filter(isUnlinked).length;
  const provenance = model.provenance.services ?? (model.source === "demo" ? "demo" : "loading");
  return (
    <div className="page catalog-page">
      <div className="page-intro">
        <h2>Catalog</h2>
        <p>
          Every indexed service, repository and workload from{" "}
          <span className="mono">GET /api/v0/catalog?limit=2000</span>, with coverage, freshness and
          truth level.
        </p>
      </div>
      <Panel
        className="flush catalog-panel"
        title={`${rows.length} entries`}
        sub={model.source === "live" ? "live catalog rows" : "demo fixtures"}
        action={
          <div className="catalog-toolbar">
            {unlinked > 0 ? (
              <span className="catalog-summary">
                {`${model.services.length - unlinked} owned · ${unlinked} unlinked`}
              </span>
            ) : null}
            <div aria-label="Catalog filters" className="seg" role="group">
              {FILTERS.map((f) => (
                <button
                  key={f.key}
                  aria-pressed={filter === f.key}
                  className={filter === f.key ? "active" : undefined}
                  onClick={() => setFilter(f.key)}
                  type="button"
                >
                  {f.label}{" "}
                  <span className="catalog-filter-count">
                    {model.services.filter((s) => matchesFilter(s, f.key)).length}
                  </span>
                </button>
              ))}
            </div>
            <div className="searchbox catalog-search">
              <input
                placeholder="Filter catalog…"
                value={q}
                onChange={(e) => setQ(e.target.value)}
              />
            </div>
          </div>
        }
      >
        <AsyncStateGuard provenance={provenance} label="catalog">
          <div
            aria-label="Catalog entries"
            className="catalog-table-scroll"
            role="region"
            tabIndex={0}
          >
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
                {rows.map((s) => {
                  const sevCounts = severityBarCounts(s.name, model.findings);
                  const envCount = s.environments.length;
                  return (
                    <tr
                      key={s.id}
                      onClick={() => onOpenService?.(s.name)}
                      style={{ cursor: "pointer" }}
                    >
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
                        {Object.keys(sevCounts).length === 0 ? (
                          <span className="t-mut">—</span>
                        ) : null}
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
        </AsyncStateGuard>
      </Panel>
    </div>
  );
}
