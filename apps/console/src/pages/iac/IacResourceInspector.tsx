// pages/iac/IacResourceInspector.tsx
// Non-modal detail rail for one IaC row: full metadata, the exact source
// location, and evidence-gated pivots (see iacResourcePivots). It takes focus
// when it opens (remounted per row); Escape or the close button dismisses it.
import { useCallback } from "react";
import { Link } from "react-router";

import { iacResourcePivots, IacSourceLocation } from "./iacLinks";
import type { IacResourceRow } from "../../console/types";

function Field({
  label,
  value,
  mono = false,
}: {
  readonly label: string;
  readonly value: string | undefined;
  readonly mono?: boolean;
}): React.JSX.Element {
  return (
    <div className="iac-field">
      <dt>{label}</dt>
      <dd className={mono ? "mono" : undefined}>{value || "—"}</dd>
    </div>
  );
}

export function IacResourceInspector({
  row,
  onClose,
}: {
  readonly row: IacResourceRow;
  readonly onClose: () => void;
}): React.JSX.Element {
  const focusOnMount = useCallback((node: HTMLElement | null) => node?.focus(), []);
  return (
    <div
      ref={focusOnMount}
      className="iac-inspector"
      role="dialog"
      aria-modal="false"
      aria-labelledby="iac-inspector-title"
      tabIndex={-1}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          onClose();
        }
      }}
    >
      <header className="iac-inspector-head">
        <div>
          <p className="iac-inspector-kicker mono">{row.kind || "resource"}</p>
          <h3 id="iac-inspector-title">{row.name || row.id}</h3>
        </div>
        <button
          type="button"
          className="drawer-close"
          aria-label="Close IaC inspector"
          onClick={onClose}
        >
          ×
        </button>
      </header>
      <dl className="iac-fields">
        <Field label="ID" value={row.id} mono />
        <Field label="Kind" value={row.kind} />
        <Field label="Type" value={row.type} mono />
        <Field label="Provider" value={row.provider} />
        <Field label="Service" value={row.service} />
        <Field label="Category" value={row.category} />
        <Field label="Module" value={row.module} mono />
        <Field label="Source" value={row.source} mono />
        <Field label="Version" value={row.version} mono />
        <Field label="Repository" value={row.repoId} mono />
        <div className="iac-field">
          <dt>Source location</dt>
          <dd className="mono">
            <IacSourceLocation row={row} />
          </dd>
        </div>
      </dl>
      <h4 className="iac-inspector-section">Pivots</h4>
      <ul className="iac-pivots">
        {iacResourcePivots(row).map((pivot) => (
          <li key={pivot.label}>
            <Link to={pivot.to}>{pivot.label}</Link>
          </li>
        ))}
      </ul>
    </div>
  );
}
