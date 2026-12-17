// pages/catalog/CatalogInventoryTable.tsx
// Accessible scrollable table view for Catalog Inventory. Preserves the
// overflow ownership contract (.catalog-table-scroll / .catalog-table).

import { Link } from "react-router";

import {
  CatalogSeverityBar,
  countSeverities,
  isUnlinkedService,
  tierTone,
} from "./CatalogCardGrid";
import { Badge, FreshDot, TruthChip } from "../../components/atoms";
import type { FindingRow, ServiceRow } from "../../console/types";

export type ManifestColumnKey = "tier" | "category" | "domain" | "language";

export interface ManifestColumn {
  readonly key: ManifestColumnKey;
  readonly label: string;
}

export interface CatalogInventoryTableProps {
  readonly findings: readonly FindingRow[];
  readonly inRouter: boolean;
  readonly manifestColumns: readonly ManifestColumn[];
  readonly onOpenService?: (name: string) => void;
  readonly totalFilteredCount: number;
  readonly visibleRows: readonly ServiceRow[];
}

function RepositoryCell({
  service,
  inRouter,
}: {
  readonly service: ServiceRow;
  readonly inRouter: boolean;
}): React.JSX.Element {
  if (isUnlinkedService(service)) return <Badge tone="warn">Unlinked</Badge>;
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

export function CatalogInventoryTable({
  findings,
  inRouter,
  manifestColumns,
  onOpenService,
  totalFilteredCount,
  visibleRows,
}: CatalogInventoryTableProps): React.JSX.Element {
  const columnCount = manifestColumns.length + 8;

  return (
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
            const sevCounts = countSeverities(s.name, findings);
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
                  <CatalogSeverityBar counts={sevCounts} />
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
          {totalFilteredCount === 0 ? (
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
}
