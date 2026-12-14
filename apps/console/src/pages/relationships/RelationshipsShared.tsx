// pages/relationships/RelationshipsShared.tsx
// Shared provenance UI components for the /relationships workbench tabs.

import { Badge } from "../../components/atoms";
import { fmt } from "../../console/types";

// ToolFilter renders a row of chips letting the user filter the edge slice by
// source_tool. Selecting the active tool again clears the filter.
// When the active tool is not in the available list (e.g. stale shared link),
// the chip is still rendered so the user can see and clear the active filter.
export function ToolFilter({
  available,
  selected,
  onChange,
}: {
  readonly available: readonly string[];
  readonly selected: string;
  readonly onChange: (tool: string) => void;
}): React.JSX.Element {
  const extraChips = selected && !available.includes(selected) ? [selected] : [];

  return (
    <div className="rel-tool-filter" aria-label="Filter edges by source tool">
      <span className="rel-tool-filter-label t-mut">Tool:</span>
      <button
        className={`rel-tool-chip${!selected ? " active" : ""}`}
        onClick={() => onChange("")}
        aria-pressed={!selected}
        type="button"
      >
        All
      </button>
      {available.map((tool) => (
        <button
          key={tool}
          className={`rel-tool-chip${selected === tool ? " active" : ""}`}
          onClick={() => onChange(selected === tool ? "" : tool)}
          aria-pressed={selected === tool}
          type="button"
        >
          {tool}
        </button>
      ))}
      {extraChips.map((tool) => (
        <button
          key={tool}
          className="rel-tool-chip active"
          onClick={() => onChange("")}
          aria-pressed={true}
          type="button"
        >
          {tool}
        </button>
      ))}
    </div>
  );
}

// SourceToolBreakdown renders the per-tool edge counts inside a verb tile row.
// Only shown for Tier-2 verbs that carry source_tool.
export function SourceToolBreakdown({
  tools,
}: {
  readonly tools: Readonly<Record<string, number>>;
}): React.JSX.Element {
  const entries = Object.entries(tools).sort((a, b) => b[1] - a[1]);
  return (
    <p className="rel-verb-tools t-mut">
      {entries.map(([tool, count], i) => (
        <span key={tool}>
          {i > 0 ? " · " : null}
          <span className="mono">{tool}</span> {fmt(count)}
        </span>
      ))}
    </p>
  );
}

// ToolLegend explains the source_tool / Tier-3 provenance model so users
// understand why some edges have no tool badge.
export function ToolLegend(): React.JSX.Element {
  return (
    <p className="rel-tool-legend t-mut">
      <Badge tone="teal">tool</Badge> badges indicate Tier-2 edges resolved from infrastructure
      tooling. Edges with no badge are Tier-1 (self-labeling) or Tier-3 code/structural edges that
      are not scoped to a specific tool.
    </p>
  );
}
