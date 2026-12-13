// pages/iac/TerraformModuleTables.tsx
// Ungrouped declaration table and grouped rollup table for the Module
// catalog. resolved_repo_id is the grant-filtered internal repository the
// server resolved from USES_MODULE edges; it links to that repository's
// source only when present. The blast-radius pivot targets the authored module
// source (falling back to moduleName) so identically named local modules do
// not collapse into one blast-radius query.
import { Link } from "react-router";

import { iacModuleImpactPath, iacSourcePath } from "./iacLinks";
import { SpecKindBadge } from "./TerraformCatalogChrome";
import { semverLabel } from "./terraformCatalogFilters";
import type {
  TerraformModuleGroup,
  TerraformModuleGroupBy,
  TerraformModuleRow,
} from "../../api/terraformCatalogTypes";
import { Badge } from "../../components/atoms";

function ResolvedRepo({ repoId }: { readonly repoId: string }): React.JSX.Element {
  if (repoId === "") return <span className="t-mut">—</span>;
  return <Link to={iacSourcePath(repoId)}>{repoId}</Link>;
}

function SourceCell({
  kind,
  source,
}: {
  readonly kind: string;
  readonly source: string;
}): React.JSX.Element {
  return (
    <div className="iac-cell-stack">
      <span className="iac-strong mono">{source || "—"}</span>
      <Badge tone="neutral">{kind || "—"}</Badge>
    </div>
  );
}

export function ModuleDeclarationTable({
  rows,
}: {
  readonly rows: readonly TerraformModuleRow[];
}): React.JSX.Element {
  return (
    <div className="table-scroll">
      <table className="tbl wide iac-table">
        <thead>
          <tr>
            <th>Module</th>
            <th>Source</th>
            <th>Version</th>
            <th>Consumers</th>
            <th>Declared in</th>
            <th>Internal repository</th>
            <th>Pivot</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr
              key={[row.scopeId, row.repoId, row.relativePath, row.lineNumber, row.moduleName].join(
                "|",
              )}
            >
              <td className="iac-strong mono">{row.moduleName || "—"}</td>
              <td className="iac-name-cell">
                <SourceCell kind={row.sourceKind} source={row.normalizedSource || row.source} />
              </td>
              <td>
                <div className="iac-cell-stack">
                  <span className="mono">
                    {semverLabel(row.rawVersion, row.versionMajor, row.versionMinor)}
                  </span>
                  <SpecKindBadge specKind={row.specKind} />
                </div>
              </td>
              <td className="mono">{row.consumerCount}</td>
              <td className="t-name iac-mono-cell">
                {row.repoId !== "" && row.relativePath !== "" ? (
                  <Link to={iacSourcePath(row.repoId, row.relativePath, row.lineNumber)}>
                    <span className="iac-link-repo">{row.repoId}</span>{" "}
                    {row.lineNumber > 0
                      ? `${row.relativePath}:${row.lineNumber}`
                      : row.relativePath}
                  </Link>
                ) : (
                  <span className="t-mut">—</span>
                )}
              </td>
              <td className="t-name iac-mono-cell">
                <ResolvedRepo repoId={row.resolvedRepoId} />
              </td>
              <td className="iac-row-pivots">
                {row.source !== "" || row.moduleName !== "" ? (
                  <Link
                    aria-label={`Blast radius for module ${row.moduleName || row.source}`}
                    to={iacModuleImpactPath(row.source || row.moduleName)}
                  >
                    Blast radius
                  </Link>
                ) : (
                  <span className="t-mut">—</span>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function ModuleGroupTable({
  groupBy,
  groups,
}: {
  readonly groupBy: TerraformModuleGroupBy;
  readonly groups: readonly TerraformModuleGroup[];
}): React.JSX.Element {
  return (
    <div className="table-scroll">
      <table className="tbl wide iac-table">
        <thead>
          <tr>
            <th>Source</th>
            {groupBy === "source_version" ? <th>Version</th> : null}
            {groupBy === "repo" ? <th>Repository</th> : null}
            <th>Declarations</th>
            <th>Consumers</th>
            <th>Internal repository</th>
          </tr>
        </thead>
        <tbody>
          {groups.map((group) => (
            <tr
              key={[
                group.repoId,
                group.normalizedSource,
                group.sourceKind,
                group.rawVersion,
                group.specKind,
              ].join("|")}
            >
              <td className="iac-name-cell">
                <SourceCell kind={group.sourceKind} source={group.normalizedSource} />
              </td>
              {groupBy === "source_version" ? (
                <td>
                  <div className="iac-cell-stack">
                    <span className="mono">
                      {semverLabel(group.rawVersion, group.versionMajor, group.versionMinor)}
                    </span>
                    <SpecKindBadge specKind={group.specKind} />
                  </div>
                </td>
              ) : null}
              {groupBy === "repo" ? (
                <td className="mono iac-mono-cell">{group.repoId || "—"}</td>
              ) : null}
              <td className="mono">{group.declarationCount}</td>
              <td className="mono">{group.consumerCount}</td>
              <td className="t-name iac-mono-cell">
                <ResolvedRepo repoId={group.resolvedRepoId} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
