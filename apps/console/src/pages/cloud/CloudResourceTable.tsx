// pages/cloud/CloudResourceTable.tsx
// Enriched resource table for one bounded page, grouped by derived resource
// family. The name opens the inspector; the owner links to the owning
// repository's source when the server resolved one; every row pivots into
// Graph Explorer by canonical id.
import { Link } from "react-router";

import {
  explorerPath,
  familyFor,
  originTone,
  repoLabel,
  repoSourcePath,
  rowFamilyRollups,
} from "./cloudFamilies";
import type { CloudResourceRow } from "../../api/cloudResources";
import { Badge } from "../../components/atoms";

const COLUMNS = 8;

function OwnerCell({ row }: { readonly row: CloudResourceRow }): React.JSX.Element {
  if (row.owningRepoId !== "") {
    return (
      <Link to={repoSourcePath(row.owningRepoId)} title={row.owningRepoId}>
        {repoLabel(row.owningRepoId)}
      </Link>
    );
  }
  return <span className="t-mut">{row.serviceName || "—"}</span>;
}

function ResourceRow({
  row,
  selected,
  onSelect,
}: {
  readonly row: CloudResourceRow;
  readonly selected: boolean;
  readonly onSelect: (id: string) => void;
}): React.JSX.Element {
  const label = row.name || row.id;
  return (
    <tr className={selected ? "cloud-row selected" : "cloud-row"}>
      <td className="mono cloud-type">{row.resourceType || "—"}</td>
      <td className="t-name" title={row.arn || row.id}>
        <button
          type="button"
          className="cloud-row-open"
          aria-expanded={selected}
          onClick={() => onSelect(row.id)}
        >
          {label}
        </button>
      </td>
      <td className="t-mut">{row.region || "—"}</td>
      <td className="t-mut mono cloud-account">{row.accountId || "—"}</td>
      <td>
        {row.managementOrigin ? (
          <Badge tone={originTone(row.managementOrigin)}>{row.managementOrigin}</Badge>
        ) : (
          <span className="t-mut">—</span>
        )}
      </td>
      <td>
        <OwnerCell row={row} />
      </td>
      <td className="t-mut">{row.state || "—"}</td>
      <td>
        <Link to={explorerPath(row.id)} aria-label={`Open ${label} in Graph Explorer`}>
          Explore
        </Link>
      </td>
    </tr>
  );
}

export function CloudResourceTable({
  rows,
  selectedId,
  onSelect,
  emptyText,
}: {
  readonly rows: readonly CloudResourceRow[];
  readonly selectedId: string;
  readonly onSelect: (id: string) => void;
  readonly emptyText: string;
}): React.JSX.Element {
  const families = rowFamilyRollups(rows);
  return (
    <div className="table-scroll">
      <table className="tbl cloud-resources-table">
        <thead>
          <tr>
            <th>Resource type</th>
            <th>Name / ID</th>
            <th>Region</th>
            <th>Account</th>
            <th>Origin</th>
            <th>Owner</th>
            <th>State</th>
            <th>
              <span className="cloud-sr-only">Explorer</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {families.map((family) => {
            const members = rows.filter((row) => familyFor(row).key === family.key);
            return [
              <tr className="group-row" key={`family:${family.key}`}>
                <td colSpan={COLUMNS}>
                  <span className="group-label" style={{ color: family.color }}>
                    {family.label}
                  </span>
                  <span className="group-meta">
                    {members.length} {members.length === 1 ? "resource" : "resources"}
                  </span>
                </td>
              </tr>,
              ...members.map((row) => (
                <ResourceRow
                  key={row.id}
                  row={row}
                  selected={row.id === selectedId}
                  onSelect={onSelect}
                />
              )),
            ];
          })}
          {rows.length === 0 ? (
            <tr>
              <td colSpan={COLUMNS} className="empty">
                {emptyText}
              </td>
            </tr>
          ) : null}
        </tbody>
      </table>
    </div>
  );
}
