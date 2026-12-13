// pages/iac/TerraformProviderTables.tsx
// Ungrouped declaration table and grouped rollup table for the Provider
// catalog. applied_state bindings have no repository or line, so they render
// as a state binding instead of a fabricated source link.
import { Link } from "react-router";

import { iacSourcePath } from "./iacLinks";
import { SpecKindBadge } from "./TerraformCatalogChrome";
import { semverLabel } from "./terraformCatalogFilters";
import type {
  TerraformProviderGroup,
  TerraformProviderGroupBy,
  TerraformProviderRow,
} from "../../api/terraformCatalogTypes";
import { Badge } from "../../components/atoms";

function SourceCell({ row }: { readonly row: TerraformProviderRow }): React.JSX.Element {
  if (row.repoId === "" || row.relativePath === "") {
    return (
      <span className="t-mut">{row.sourceKind === "applied_state" ? "State binding" : "—"}</span>
    );
  }
  const label = row.lineNumber > 0 ? `${row.relativePath}:${row.lineNumber}` : row.relativePath;
  return (
    <Link to={iacSourcePath(row.repoId, row.relativePath, row.lineNumber)}>
      <span className="iac-link-repo">{row.repoId}</span> {label}
    </Link>
  );
}

export function ProviderDeclarationTable({
  rows,
}: {
  readonly rows: readonly TerraformProviderRow[];
}): React.JSX.Element {
  return (
    <div className="table-scroll">
      <table className="tbl wide iac-table">
        <thead>
          <tr>
            <th>Provider source</th>
            <th>Source kind</th>
            <th>Version</th>
            <th>Lock hashes</th>
            <th>Declared in</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr
              key={[
                row.scopeId,
                row.repoId,
                row.relativePath,
                row.lineNumber,
                row.providerName,
                row.providerAlias,
                row.sourceKind,
              ].join("|")}
            >
              <td className="iac-name-cell">
                <div className="iac-cell-stack">
                  <span className="iac-strong mono">{row.providerSource || "—"}</span>
                  <small>
                    {row.providerName || "—"}
                    {row.providerAlias ? ` · alias ${row.providerAlias}` : ""}
                  </small>
                </div>
              </td>
              <td>
                <Badge tone="neutral">{row.sourceKind || "—"}</Badge>
              </td>
              <td>
                <div className="iac-cell-stack">
                  <span className="mono">
                    {semverLabel(row.rawVersion, row.versionMajor, row.versionMinor)}
                  </span>
                  <SpecKindBadge specKind={row.specKind} />
                </div>
              </td>
              <td className="mono">{row.hashCount}</td>
              <td className="t-name iac-mono-cell">
                <SourceCell row={row} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function groupTitle(group: TerraformProviderGroup, groupBy: TerraformProviderGroupBy): string {
  if (groupBy === "repo") return group.repoId || "(no repository)";
  if (groupBy === "version") {
    return `${group.providerSource} @ ${semverLabel(group.rawVersion, group.versionMajor, group.versionMinor)}`;
  }
  return group.providerSource || "—";
}

export function ProviderGroupTable({
  groupBy,
  groups,
}: {
  readonly groupBy: TerraformProviderGroupBy;
  readonly groups: readonly TerraformProviderGroup[];
}): React.JSX.Element {
  return (
    <div className="table-scroll">
      <table className="tbl wide iac-table">
        <thead>
          <tr>
            <th>Group</th>
            <th>Declarations</th>
            <th>Repositories</th>
            <th>Exact pins</th>
            <th>Source kinds</th>
            <th>Version range</th>
          </tr>
        </thead>
        <tbody>
          {groups.map((group) => (
            <tr
              key={[group.repoId, group.providerSource, group.rawVersion, group.specKind].join("|")}
            >
              <td className="iac-name-cell">
                <div className="iac-cell-stack">
                  <span className="iac-strong mono">{groupTitle(group, groupBy)}</span>
                  {groupBy === "repo" ? (
                    <small className="mono">{group.providerSource}</small>
                  ) : null}
                  {groupBy === "version" ? <SpecKindBadge specKind={group.specKind} /> : null}
                </div>
              </td>
              <td className="mono">{group.declarationCount}</td>
              <td className="mono">{group.repoCount || "—"}</td>
              <td className="mono">{groupBy === "provider_source" ? group.exactCount : "—"}</td>
              <td>{group.sourceKinds.length > 0 ? group.sourceKinds.join(", ") : "—"}</td>
              <td className="mono">
                {group.minVersion || group.maxVersion
                  ? `${group.minVersion || "?"} – ${group.maxVersion || "?"}`
                  : "—"}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
