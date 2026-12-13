// pages/iac/iacLinks.tsx
// Router links and pivots for the /iac workbench (#12728). Source links use
// React Router <Link> so following one never reloads the console. Pivots are
// offered only when the row carries the evidence the target page needs: a
// blast-radius pivot needs a module name, a repository pivot needs a repo id.
import { Link } from "react-router";

import type { IacResourceRow } from "../../console/types";

export interface IacPivot {
  readonly label: string;
  readonly to: string;
}

/** Source viewer path for a repository file, optionally anchored at a line. */
export function iacSourcePath(
  repoId: string,
  relativePath = "",
  line: number | null = null,
): string {
  const base = `/repositories/${encodeURIComponent(repoId)}/source`;
  if (relativePath === "") return base;
  const params = new URLSearchParams({ path: relativePath });
  if (line !== null && line > 0) params.set("lineStart", String(line));
  return `${base}?${params.toString()}`;
}

/** Impact workbench path for a Terraform module target, optionally narrowed to a repo. */
export function iacModuleImpactPath(moduleName: string, repoId = ""): string {
  const params = new URLSearchParams({ kind: "terraform_module", target: moduleName });
  const trimmedRepo = repoId.trim();
  if (trimmedRepo !== "") params.set("repoId", trimmedRepo);
  return `/impact?${params.toString()}`;
}

/** Module name a row can be investigated under, or "" when it has none. */
export function iacRowModuleTarget(row: IacResourceRow): string {
  if (row.kind === "module" && row.name.trim() !== "") return row.name.trim();
  return row.module.trim();
}

export function iacResourcePivots(row: IacResourceRow): readonly IacPivot[] {
  const pivots: IacPivot[] = [
    {
      label: "Open in Graph Explorer",
      to: `/explorer?q=${encodeURIComponent(row.name || row.id)}`,
    },
  ];
  const moduleTarget = iacRowModuleTarget(row);
  if (moduleTarget !== "") {
    pivots.push({
      label: "Investigate blast radius",
      to: iacModuleImpactPath(moduleTarget, row.repoId),
    });
  }
  if (row.repoId !== "") {
    pivots.push({ label: "Repository source", to: iacSourcePath(row.repoId) });
  }
  pivots.push({ label: "Cloud & IaC drift", to: "/cloud-drift" });
  return pivots;
}

export function IacSourceLocation({ row }: { readonly row: IacResourceRow }): React.JSX.Element {
  if (!row.repoId || !row.relativePath) return <span className="t-mut">Source unavailable</span>;
  const label =
    row.lineNumber === null || row.lineNumber <= 0
      ? row.relativePath
      : `${row.relativePath}:${row.lineNumber}`;
  return <Link to={iacSourcePath(row.repoId, row.relativePath, row.lineNumber)}>{label}</Link>;
}
