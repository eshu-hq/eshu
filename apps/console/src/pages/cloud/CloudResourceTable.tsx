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
import { formatAccountDisplay, formatResourceIdentity } from "../../console/identityFormat";

function cloudTableOriginLabel(row: CloudResourceRow): {
  readonly label: string;
  readonly tone: "teal" | "warn" | "violet" | "neutral" | "ember";
} {
  const origin = row.managementOrigin.trim().toLowerCase();
  const managedBy = (row.attributes.managed_by ?? row.attributes.iac_tool ?? "").toLowerCase();
  if (managedBy.includes("crossplane") || origin.includes("crossplane")) {
    return { label: "Crossplane", tone: "teal" };
  }
  if (managedBy.includes("kubernetes") || managedBy.includes("k8s") || origin.includes("k8s")) {
    return { label: "Kubernetes", tone: "teal" };
  }
  if (row.terraformStateAddress || origin === "applied" || origin.includes("terraform")) {
    return { label: "Terraform", tone: "teal" };
  }
  if (origin === "declared") {
    return { label: "Declared IaC", tone: "violet" };
  }
  if (origin === "observed") {
    return { label: "Unmanaged", tone: "warn" };
  }
  return { label: row.managementOrigin || "Unknown", tone: originTone(row.managementOrigin) };
}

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
  const idFmt = formatResourceIdentity({
    id: row.id,
    instanceProfile: row.attributes.instance_profile_arn ?? row.attributes.instance_profile,
    name: row.name,
  });
  const acctFmt = formatAccountDisplay(
    row.accountId,
    row.attributes.account_name ?? row.attributes.account_alias,
  );
  const originBadge = cloudTableOriginLabel(row);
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
          {idFmt.primary}
        </button>
        {idFmt.secondary ? (
          <div className="t-mut mono cloud-uid" style={{ fontSize: "0.72rem" }}>
            {idFmt.secondary}
          </div>
        ) : null}
      </td>
      <td className="t-mut">{row.region || "—"}</td>
      <td className="t-mut mono cloud-account">{acctFmt.combined}</td>
      <td>
        {row.managementOrigin || row.terraformStateAddress ? (
          <Badge tone={originBadge.tone}>{originBadge.label}</Badge>
        ) : (
          <span className="t-mut">—</span>
        )}
      </td>
      <td>
        <OwnerCell row={row} />
      </td>
      <td className="t-mut">{row.state || "—"}</td>
      <td>
        <Link to={explorerPath(row.id)} aria-label={`Open ${idFmt.primary} in Graph Explorer`}>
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
