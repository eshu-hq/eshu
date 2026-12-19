import { useMemo, useState } from "react";

import type { CollectorReadinessRow, CollectorReadinessState } from "../api/collectorReadiness";
import type { SectionProvenance } from "../api/eshuConsoleLive";
import { Badge, CollectorGlyph, Panel } from "../components/atoms";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import "./collectorReadinessPage.css";

interface CollectorReadinessPageProps {
  readonly provenance: SectionProvenance;
  readonly rows: readonly CollectorReadinessRow[];
}

type ReadinessFilter = "all" | "blocked" | "failed" | "implemented" | "unsupported";

const STATE_TONE: Record<CollectorReadinessState, "crit" | "neutral" | "teal" | "warn"> = {
  disabled: "neutral",
  failed: "crit",
  gated: "warn",
  implemented: "teal",
  partial: "warn",
  permission_hidden: "neutral",
  stale: "warn",
  unsupported: "neutral",
};

export function CollectorReadinessPage({
  provenance,
  rows,
}: CollectorReadinessPageProps): React.JSX.Element {
  const [filter, setFilter] = useState<ReadinessFilter>("all");
  const [query, setQuery] = useState("");

  const loading = provenance === "loading";
  const unavailable = provenance === "unavailable";
  const pending = loading || unavailable;
  const pendingSub = loading ? "loading" : "source offline";
  const implemented = rows.filter((row) => row.state === "implemented").length;
  const failed = rows.filter((row) => row.state === "failed").length;
  const blocked = rows.filter((row) =>
    ["failed", "gated", "partial", "stale"].includes(row.state),
  ).length;
  const hidden = rows.filter((row) => row.state === "permission_hidden").length;
  const unsupported = rows.filter((row) => row.state === "unsupported").length;

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return rows.filter((row) => {
      if (filter === "failed" && row.state !== "failed") return false;
      if (filter === "blocked" && !["failed", "gated", "partial", "stale"].includes(row.state)) {
        return false;
      }
      if (filter === "implemented" && row.state !== "implemented") return false;
      if (filter === "unsupported" && row.state !== "unsupported") return false;
      if (needle === "") return true;
      return `${row.displayName} ${row.instanceId} ${row.kind} ${row.family} ${row.stateLabel} ${row.blockingGate}`
        .toLowerCase()
        .includes(needle);
    });
  }, [filter, query, rows]);

  const groups = useMemo(() => groupedRows(filtered), [filtered]);
  const pills: readonly { readonly id: ReadinessFilter; readonly label: string }[] = [
    { id: "all", label: `All (${rows.length})` },
    { id: "failed", label: `Failed (${failed})` },
    { id: "blocked", label: `Blocked (${blocked})` },
    { id: "implemented", label: `Implemented (${implemented})` },
    { id: "unsupported", label: `Unsupported (${unsupported})` },
  ];

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "cr-implemented",
      kicker: "Implemented",
      value: pending ? "—" : implemented,
      sub: pending ? pendingSub : "promotion contract met",
      tone: pending ? "neutral" : "teal",
      active: filter === "implemented" && !pending,
      onSelect: pending
        ? undefined
        : () => setFilter((prev) => (prev === "implemented" ? "all" : "implemented")),
    },
    {
      id: "cr-blocked",
      kicker: "Blocked",
      value: pending ? "—" : blocked,
      sub: pending ? pendingSub : "partial, gated, stale, failed",
      tone: pending ? "neutral" : failed > 0 ? "crit" : blocked > 0 ? "ember" : "neutral",
      active: filter === "blocked" && !pending,
      onSelect: pending
        ? undefined
        : () => setFilter((prev) => (prev === "blocked" ? "all" : "blocked")),
    },
    {
      id: "cr-hidden",
      kicker: "Permission hidden",
      value: pending ? "—" : hidden,
      sub: pending ? pendingSub : "redacted by scope",
      tone: "neutral",
    },
    {
      id: "cr-unsupported",
      kicker: "Unsupported",
      value: pending ? "—" : unsupported,
      sub: pending ? pendingSub : "no configured instance",
      tone: "neutral",
      active: filter === "unsupported" && !pending,
      onSelect: pending
        ? undefined
        : () => setFilter((prev) => (prev === "unsupported" ? "all" : "unsupported")),
    },
  ];

  const headerBadge = loading ? (
    <Badge tone="neutral">Loading</Badge>
  ) : unavailable ? (
    <Badge tone="crit">Unavailable</Badge>
  ) : failed > 0 ? (
    <Badge tone="crit">{failed} failed</Badge>
  ) : blocked > 0 ? (
    <Badge tone="warn">{blocked} blocked</Badge>
  ) : (
    <Badge tone="teal">{implemented} ready</Badge>
  );

  return (
    <div className="page collector-readiness-page">
      <StudioHeader
        eyebrow="PLATFORM · COLLECTORS"
        title="Collector Readiness"
        badge={headerBadge}
        description="Promotion proof across the generated collector readiness catalog, keeping implemented, blocked, permission-hidden, and unsupported families distinct."
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Collector readiness posture" tiles={postureTiles} />
      </div>

      <Panel className="mt" title="Readiness source" sub={`snapshot ${provenance}`}>
        <p className="empty" style={{ padding: "4px 0", textAlign: "left" }}>
          Backed by <span className="mono">GET /api/v0/status/collector-readiness</span>. Each row
          carries last proof, queue/fact/reducer/API/MCP evidence, and the current blocking gate.
          Permission-hidden and unsupported states are separate so an absent collector is not
          confused with redacted evidence.
        </p>
      </Panel>
      {rows.length > 0 ? (
        <div className="collector-readiness-toolbar mt">
          <div
            className="collector-readiness-pills"
            role="group"
            aria-label="Filter collectors by readiness state"
          >
            {pills.map((pill) => (
              <button
                key={pill.id}
                type="button"
                aria-pressed={filter === pill.id}
                className={`collector-readiness-pill${filter === pill.id ? " active" : ""}`}
                onClick={() => setFilter(pill.id)}
              >
                {pill.label}
              </button>
            ))}
          </div>
          <div className="searchbox compact">
            <input
              aria-label="Filter collector readiness"
              placeholder="Filter collector, instance, or gate…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
        </div>
      ) : null}
      {groups.map(([family, familyRows]) => (
        <section aria-label={family} className="collector-readiness-family mt" key={family}>
          <Panel className="flush" title={family} sub={`${familyRows.length} collectors`}>
            <div
              aria-label={`${family} collector readiness table`}
              className="collector-readiness-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl collector-readiness-table">
                <colgroup>
                  <col style={{ width: "22%" }} />
                  <col style={{ width: "13%" }} />
                  <col style={{ width: "20%" }} />
                  <col style={{ width: "21%" }} />
                  <col style={{ width: "24%" }} />
                </colgroup>
                <thead>
                  <tr>
                    <th>Collector</th>
                    <th>State</th>
                    <th>Last proof</th>
                    <th>Evidence</th>
                    <th>Blocking gate</th>
                  </tr>
                </thead>
                <tbody>
                  {familyRows.map((row) => (
                    <tr key={`${row.kind}:${row.instanceId}`}>
                      <td>
                        <span className="collector-readiness-collector">
                          <CollectorGlyph kind={row.kind} />
                          <span>
                            <strong>{row.displayName}</strong>
                            <small className="mono">{row.instanceId || row.kind}</small>
                          </span>
                        </span>
                      </td>
                      <td>
                        <Badge tone={STATE_TONE[row.state]}>{row.stateLabel}</Badge>
                      </td>
                      <td className="mono">{row.lastProof}</td>
                      <td>
                        <EvidenceList evidence={row.evidence} readback={row.reducerReadback} />
                      </td>
                      <td>
                        <BlockingGate row={row} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </Panel>
        </section>
      ))}
      {rows.length === 0 ? (
        <Panel className="mt">
          <p className="empty">No collector readiness rows from this source.</p>
        </Panel>
      ) : groups.length === 0 ? (
        <Panel className="mt">
          <p className="empty">No collectors match the active readiness filter.</p>
        </Panel>
      ) : null}
    </div>
  );
}

function EvidenceList({
  evidence,
  readback,
}: {
  readonly evidence: readonly string[];
  readonly readback: string;
}): React.JSX.Element {
  const labels = evidence.length > 0 ? evidence : ["no evidence"];
  return (
    <span className="collector-readiness-evidence">
      {labels.map((label) => (
        <Badge key={label} tone={label === "no evidence" ? "neutral" : "teal"}>
          {label}
        </Badge>
      ))}
      <small className="mono">{readback}</small>
    </span>
  );
}

function BlockingGate({ row }: { readonly row: CollectorReadinessRow }): React.JSX.Element {
  return (
    <span className="collector-readiness-blocker">
      <strong>{row.blockingGate}</strong>
      <small>
        {row.claimDriven ? `${row.claimState} / ${row.sourceScope}` : `direct / ${row.sourceScope}`}
      </small>
    </span>
  );
}

function groupedRows(
  rows: readonly CollectorReadinessRow[],
): readonly (readonly [string, readonly CollectorReadinessRow[]])[] {
  const groups = new Map<string, CollectorReadinessRow[]>();
  for (const row of rows) {
    const group = groups.get(row.family) ?? [];
    group.push(row);
    groups.set(row.family, group);
  }
  return [...groups.entries()].map(
    ([family, familyRows]) =>
      [
        family,
        familyRows
          .slice()
          .sort(
            (a, b) =>
              stateRank(a.state) - stateRank(b.state) || a.displayName.localeCompare(b.displayName),
          ),
      ] as const,
  );
}

function stateRank(state: CollectorReadinessState): number {
  if (state === "failed") return 0;
  if (state === "partial" || state === "stale") return 1;
  if (state === "gated") return 2;
  if (state === "implemented") return 3;
  if (state === "permission_hidden") return 4;
  if (state === "unsupported") return 5;
  return 6;
}
