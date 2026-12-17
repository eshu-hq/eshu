// pages/SurfaceInventoryPage.tsx
// Surface inventory readiness catalog. Lists the classified surfaces from
// GET /api/v0/surface-inventory — category, readiness lane, owner, proof, docs,
// and notes. The same embedded artifact backs the HTTP API, so this surface is
// in parity with it. It never fabricates state: an unavailable source renders a
// truthful empty state, not invented surfaces. Each readiness lane is shown
// exactly as classified — only "implemented" reads as production-ready; gated,
// foundation_only, and the other lanes get distinct, non-ready styling so the
// page never implies readiness a surface does not have.
import { useMemo, useState } from "react";

import type { EshuApiClient } from "../api/client";
import { loadSurfaceInventory } from "../api/surfaceInventory";
import type { SurfaceInventoryPage as SurfaceInventoryResult } from "../api/surfaceInventory";
import { Panel, StatTile, Badge, TruthChip, FreshDot } from "../components/atoms";
import { uiTruth, uiFresh } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import "./liveInventory.css";

// READINESS_TONE maps each readiness lane to a Badge tone. Only "implemented"
// uses the production-ready (teal) tone. Every other lane gets a distinct,
// caveat-bearing tone so the page never implies readiness a surface lacks.
const READINESS_TONE: Record<string, "neutral" | "teal" | "ember" | "crit" | "warn" | "violet"> = {
  implemented: "teal",
  partial: "warn",
  gated: "ember",
  foundation_only: "violet",
  fixture_only: "violet",
  research_only: "neutral",
  not_implemented: "neutral",
  unsupported: "crit",
};

type ReadinessLaneFilter = "all" | "implemented" | "gated_foundation" | "other";

function readinessLabel(readiness: string): string {
  return readiness.replace(/_/g, " ");
}

function categoryLabel(category: string): string {
  return category.replace(/_/g, " ");
}

export function SurfaceInventoryPage({
  client,
  sourceLabel = "live",
}: {
  readonly client?: EshuApiClient;
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [refreshNonce, setRefreshNonce] = useState(0);
  const [laneFilter, setLaneFilter] = useState<ReadinessLaneFilter>("all");
  const [categoryFilter, setCategoryFilter] = useState<string>("all");
  const [q, setQ] = useState("");

  const resource = useAsyncResource<SurfaceInventoryResult>(
    () => loadSurfaceInventory(client!, { limit: 1000 }),
    [client, refreshNonce],
    {
      enabled: Boolean(client),
      fallbackError: "Surface inventory unavailable from this source.",
    },
  );

  const page = client ? resource.data : null;
  const isLoading = Boolean(client) && page === null && !resource.error;
  const provenance: "live" | "empty" | "unavailable" = !client
    ? "live"
    : resource.error
      ? "unavailable"
      : (page?.provenance ?? "live");
  const truthLevel = page?.truth?.level;
  const freshState = page?.truth?.freshness.state;

  const all = useMemo(() => page?.rows ?? [], [page]);
  const implementedCount = all.filter((r) => r.readiness === "implemented").length;
  const gatedCount = all.filter(
    (r) => r.readiness === "gated" || r.readiness === "foundation_only",
  ).length;
  const otherCount = all.length - implementedCount - gatedCount;

  const categories = useMemo(
    () => [...new Set(all.map((r) => r.category).filter(Boolean))].sort(),
    [all],
  );
  const effectiveCategory =
    categoryFilter === "all" || categories.includes(categoryFilter) ? categoryFilter : "all";

  const filtered = useMemo(() => {
    const needle = q.trim().toLowerCase();
    return all.filter((r) => {
      if (laneFilter === "implemented" && r.readiness !== "implemented") return false;
      if (
        laneFilter === "gated_foundation" &&
        r.readiness !== "gated" &&
        r.readiness !== "foundation_only"
      ) {
        return false;
      }
      if (
        laneFilter === "other" &&
        (r.readiness === "implemented" ||
          r.readiness === "gated" ||
          r.readiness === "foundation_only")
      ) {
        return false;
      }
      if (effectiveCategory !== "all" && r.category !== effectiveCategory) return false;
      if (needle === "") return true;
      const hay = `${r.category} ${r.name} ${r.readiness} ${r.owner} ${r.notes}`.toLowerCase();
      return hay.includes(needle);
    });
  }, [all, effectiveCategory, laneFilter, q]);

  const pills: readonly { readonly id: ReadinessLaneFilter; readonly label: string }[] = [
    { id: "all", label: `All (${all.length})` },
    { id: "implemented", label: `Implemented (${implementedCount})` },
    { id: "gated_foundation", label: `Gated / Foundation (${gatedCount})` },
    { id: "other", label: `Other (${otherCount})` },
  ];

  const sub = isLoading
    ? "loading…"
    : provenance === "unavailable"
      ? "unavailable"
      : `${sourceLabel} · ${filtered.length} shown`;

  return (
    <div className="page">
      <div className="page-intro">
        <h2>Surface Inventory</h2>
        <p>
          Readiness catalog from <span className="mono">GET /api/v0/surface-inventory</span>:
          category, readiness lane, owner, proof, docs, and notes. Only the
          <span className="mono"> implemented</span> lane is production-ready.
        </p>
      </div>

      <div className="grid g-4">
        <StatTile
          label="Surfaces"
          value={isLoading || provenance === "unavailable" ? "—" : all.length}
          color="var(--teal)"
          sub="classified surfaces"
        />
        <StatTile
          label="Implemented"
          value={isLoading || provenance === "unavailable" ? "—" : implementedCount}
          color="var(--blue)"
          sub="production-ready"
        />
        <StatTile
          label="Gated / foundation"
          value={isLoading || provenance === "unavailable" ? "—" : gatedCount}
          color="var(--ember)"
          sub="not production-ready"
        />
        <StatTile
          label="Shown"
          value={isLoading || provenance === "unavailable" ? "—" : filtered.length}
          color="var(--violet)"
          sub="after filter"
        />
      </div>

      <Panel
        className="flush mt"
        title="Surface inventory"
        sub={sub}
        action={
          <div className="panel-action-stack">
            {truthLevel ? <TruthChip level={uiTruth(truthLevel)} /> : null}
            {freshState ? <FreshDot state={uiFresh(freshState)} /> : null}
            {client ? (
              <button
                className="btn-ghost"
                disabled={resource.loading}
                onClick={() => setRefreshNonce((n) => n + 1)}
                type="button"
              >
                Refresh
              </button>
            ) : null}
          </div>
        }
      >
        {isLoading ? (
          <div className="conn-state compact">
            <div className="conn-spinner" aria-hidden />
            <p>Loading surface inventory…</p>
          </div>
        ) : provenance === "unavailable" ? (
          <p className="empty">Surface inventory unavailable from this source.</p>
        ) : (
          <>
            <div className="catalog-toolbar">
              <div
                className="catalog-filter-pills"
                role="group"
                aria-label="Filter surfaces by readiness"
              >
                {pills.map((pill) => (
                  <button
                    key={pill.id}
                    type="button"
                    aria-pressed={laneFilter === pill.id}
                    className={`catalog-pill${laneFilter === pill.id ? " active" : ""}`}
                    onClick={() => setLaneFilter(pill.id)}
                  >
                    {pill.label}
                  </button>
                ))}
              </div>
              <div className="panel-action-stack">
                {categories.length > 1 ? (
                  <select
                    aria-label="Filter by category"
                    className="popover-input"
                    value={effectiveCategory}
                    onChange={(e) => setCategoryFilter(e.target.value)}
                  >
                    <option value="all">All categories</option>
                    {categories.map((cat) => (
                      <option key={cat} value={cat}>
                        {categoryLabel(cat)}
                      </option>
                    ))}
                  </select>
                ) : null}
                <div className="searchbox compact">
                  <input
                    aria-label="Filter surfaces"
                    placeholder="Filter surfaces…"
                    value={q}
                    onChange={(e) => setQ(e.target.value)}
                  />
                </div>
              </div>
            </div>
            <div
              aria-label="Surface inventory table"
              className="table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl catalog-table">
                <colgroup>
                  <col style={{ width: "30%" }} />
                  <col style={{ width: "12%" }} />
                  <col style={{ width: "14%" }} />
                  <col style={{ width: "14%" }} />
                  <col style={{ width: "15%" }} />
                  <col style={{ width: "15%" }} />
                </colgroup>
                <thead>
                  <tr>
                    <th>Surface</th>
                    <th>Category</th>
                    <th>Readiness</th>
                    <th>Owner</th>
                    <th>Proof</th>
                    <th>Docs</th>
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((r) => (
                    <tr key={`${r.category}:${r.name}`}>
                      <td className="t-name">
                        {r.name}
                        {r.notes ? (
                          <div className="t-mut" style={{ fontSize: ".72rem", marginTop: 2 }}>
                            {r.notes}
                          </div>
                        ) : null}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".72rem" }}>
                        {categoryLabel(r.category)}
                      </td>
                      <td>
                        <Badge tone={READINESS_TONE[r.readiness] ?? "neutral"}>
                          {readinessLabel(r.readiness)}
                        </Badge>
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".72rem" }}>
                        {r.owner || "—"}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".72rem" }}>
                        {r.proof || "—"}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".72rem" }}>
                        {r.docs.length === 0 ? "—" : r.docs.join(", ")}
                      </td>
                    </tr>
                  ))}
                  {filtered.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="empty">
                        {q !== "" || laneFilter !== "all" || effectiveCategory !== "all"
                          ? "No surfaces match this filter."
                          : "No surfaces from this source."}
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          </>
        )}
      </Panel>
    </div>
  );
}
