// pages/iac/IacKindChips.tsx
// One-click kind switcher. Counts come only from the authoritative
// include_facets summary; a kind the summary does not report (state-resource
// and backend on config-only summaries) shows its label without a number
// rather than a fabricated zero. Label and count share one text node.
import { iacKindLabel } from "./iacFilters";
import { IAC_RESOURCE_KINDS } from "../../api/iacResources";
import type { IacInventorySummary, IacResourceKind } from "../../api/iacResources";

export function IacKindChips({
  active,
  busy,
  summary,
  onSelect,
}: {
  readonly active: IacResourceKind;
  readonly busy: boolean;
  readonly summary: IacInventorySummary | null;
  readonly onSelect: (kind: IacResourceKind) => void;
}): React.JSX.Element {
  return (
    <div className="iac-kind-chips" role="group" aria-label="IaC kinds">
      {IAC_RESOURCE_KINDS.map((kind) => {
        const count = summary?.byKind[kind];
        const label =
          count === undefined
            ? iacKindLabel(kind)
            : `${iacKindLabel(kind)} · ${count.toLocaleString("en-US")}`;
        return (
          <button
            aria-pressed={kind === active}
            className={kind === active ? "iac-chip active" : "iac-chip"}
            disabled={busy}
            key={kind}
            onClick={() => onSelect(kind)}
            type="button"
          >
            {label}
          </button>
        );
      })}
    </div>
  );
}
