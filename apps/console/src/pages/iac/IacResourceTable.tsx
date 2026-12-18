// pages/iac/IacResourceTable.tsx
// Resource table for the Resources tab. Each name is a button that selects
// the row into the inspector, so selection works from the keyboard. Module
// rows show their source and version instead of type and provider.
import { IacSourceLocation } from "./iacLinks";
import type { IacResourceKind } from "../../api/iacResources";
import { Badge } from "../../components/atoms";
import type { IacResourceRow } from "../../console/types";

export type IacTableStatus = "rows" | "unavailable" | "loading" | "error" | "empty" | "no-matches";

function StatusRow({
  error,
  status,
}: {
  readonly error: string;
  readonly status: IacTableStatus;
}): React.JSX.Element | null {
  const message =
    status === "unavailable"
      ? "IaC inventory is not available from this API (it requires the authoritative graph profile)."
      : status === "loading"
        ? "Loading current IaC inventory…"
        : status === "error"
          ? `Failed to load IaC resources: ${error}`
          : status === "empty"
            ? "No Terraform/IaC resources have been indexed yet."
            : status === "no-matches"
              ? "No resources match the current filter."
              : null;
  if (message === null) return null;
  return (
    <tr>
      <td colSpan={5} className="empty">
        {message}
      </td>
    </tr>
  );
}

export function IacResourceTable({
  error,
  kind,
  rows,
  selectedId,
  status,
  onSelect,
}: {
  readonly error: string;
  readonly kind: IacResourceKind;
  readonly rows: readonly IacResourceRow[];
  readonly selectedId: string | null;
  readonly status: IacTableStatus;
  readonly onSelect: (row: IacResourceRow) => void;
}): React.JSX.Element {
  const modules = kind === "module";
  return (
    <div aria-label="IaC resources table" className="table-scroll" role="region" tabIndex={0}>
      <table className="tbl wide iac-table">
        <thead>
          <tr>
            <th>Name</th>
            <th>{modules ? "Source" : "Type"}</th>
            <th>{modules ? "Version" : "Provider"}</th>
            <th>Module</th>
            <th>Path</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.id} className={selectedId === r.id ? "iac-row selected" : "iac-row"}>
              <td className="iac-name-cell">
                <div className="iac-cell-stack">
                  <button type="button" className="iac-row-open" onClick={() => onSelect(r)}>
                    {r.name || "—"}
                  </button>
                  <small>{r.resourceName || r.kind}</small>
                </div>
              </td>
              <td className="t-name iac-mono-cell">{(modules ? r.source : r.type) || "—"}</td>
              <td>
                {modules ? (
                  <span className="t-name iac-mono-cell">{r.version || "—"}</span>
                ) : r.provider ? (
                  <Badge tone="violet">{r.provider}</Badge>
                ) : (
                  <span className="t-mut">—</span>
                )}
              </td>
              <td className="t-name iac-mono-cell">{r.module || "—"}</td>
              <td className="t-name iac-mono-cell">
                <IacSourceLocation row={r} />
              </td>
            </tr>
          ))}
          <StatusRow error={error} status={status} />
        </tbody>
      </table>
    </div>
  );
}
