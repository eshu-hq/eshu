// pages/CapabilityMatrixPage.tsx
// Capability maturity matrix. Lists the reconciled capability catalog from
// GET /api/v0/capabilities — maturity, public surfaces, proof signals, owner
// package, known gaps, and linked issues. The same embedded artifact backs the
// HTTP API and the MCP get_capability_catalog tool, so this surface is in parity
// with both. It never fabricates state: an unavailable source renders a truthful
// empty state, not invented capabilities.
import { useMemo, useState } from "react";

import { loadCapabilityCatalog } from "../api/capabilityCatalog";
import type { CapabilityCatalogPage } from "../api/capabilityCatalog";
import type { EshuApiClient } from "../api/client";
import { Badge, FreshDot, Panel, TruthChip } from "../components/atoms";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import { uiFresh, uiTruth } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import "./liveInventory.css";

const MATURITY_TONE: Record<string, "neutral" | "teal" | "ember" | "crit" | "warn" | "violet"> = {
  general_availability: "teal",
  experimental: "violet",
  preview: "warn",
  gated: "ember",
  degraded: "crit",
  not_implemented: "neutral",
};

type MaturityFilter =
  | "all"
  | "general_availability"
  | "gated_degraded"
  | "experimental"
  | "preview";

function maturityLabel(maturity: string): string {
  return maturity.replace(/_/g, " ");
}

export function CapabilityMatrixPage({
  client,
  sourceLabel = "live",
}: {
  readonly client?: EshuApiClient;
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [refreshNonce, setRefreshNonce] = useState(0);
  const [maturityFilter, setMaturityFilter] = useState<MaturityFilter>("all");
  const [q, setQ] = useState("");

  const resource = useAsyncResource<CapabilityCatalogPage>(
    () => loadCapabilityCatalog(client!, { limit: 500 }),
    [client, refreshNonce],
    {
      enabled: Boolean(client),
      fallbackError: "Capability catalog unavailable from this source.",
    },
  );

  const page = client ? resource.data : null;
  const isLoading = Boolean(client) && page === null && !resource.error;
  const provenance: "live" | "empty" | "unavailable" = !client
    ? "unavailable"
    : resource.error
      ? "unavailable"
      : (page?.provenance ?? "live");
  const truthLevel = page?.truth?.level;
  const freshState = page?.truth?.freshness.state;
  const unavailable = provenance === "unavailable";
  const pending = isLoading || unavailable;

  const all = useMemo(() => page?.rows ?? [], [page]);
  const gaCount = all.filter((r) => r.maturity === "general_availability").length;
  const gatedCount = all.filter((r) => r.maturity === "gated" || r.maturity === "degraded").length;
  const expCount = all.filter((r) => r.maturity === "experimental").length;
  const previewCount = all.filter((r) => r.maturity === "preview").length;

  const filtered = useMemo(() => {
    const needle = q.trim().toLowerCase();
    return all.filter((r) => {
      if (maturityFilter === "general_availability" && r.maturity !== "general_availability") {
        return false;
      }
      if (
        maturityFilter === "gated_degraded" &&
        r.maturity !== "gated" &&
        r.maturity !== "degraded"
      ) {
        return false;
      }
      if (maturityFilter === "experimental" && r.maturity !== "experimental") return false;
      if (maturityFilter === "preview" && r.maturity !== "preview") return false;
      if (needle === "") return true;
      const surfaces = r.surfaces.map((s) => `${s.tool} ${s.kind}`).join(" ");
      const hay =
        `${r.capability} ${r.displayName} ${r.maturity} ${r.ownerPackage} ${surfaces}`.toLowerCase();
      return hay.includes(needle);
    });
  }, [all, maturityFilter, q]);

  const pills: readonly { readonly id: MaturityFilter; readonly label: string }[] = [
    { id: "all", label: `All (${all.length})` },
    { id: "general_availability", label: `GA (${gaCount})` },
    { id: "gated_degraded", label: `Gated / Degraded (${gatedCount})` },
    { id: "experimental", label: `Experimental (${expCount})` },
    { id: "preview", label: `Preview (${previewCount})` },
  ];

  const sub = isLoading
    ? "loading…"
    : unavailable
      ? "unavailable"
      : `${sourceLabel} · ${filtered.length} shown`;

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "cap-total",
      kicker: "Capabilities",
      value: pending ? "—" : all.length,
      sub: isLoading
        ? "loading catalog"
        : unavailable
          ? "source offline"
          : "reconciled catalog entries",
      tone: pending ? "neutral" : "teal",
      active: maturityFilter === "all" && !pending,
      onSelect: pending ? undefined : () => setMaturityFilter("all"),
    },
    {
      id: "cap-ga",
      kicker: "Generally available",
      value: pending ? "—" : gaCount,
      sub: isLoading ? "loading catalog" : unavailable ? "source offline" : "production-supported",
      tone: pending ? "neutral" : "teal",
      active: maturityFilter === "general_availability",
      onSelect: pending
        ? undefined
        : () =>
            setMaturityFilter((prev) =>
              prev === "general_availability" ? "all" : "general_availability",
            ),
    },
    {
      id: "cap-gated",
      kicker: "Gated / degraded",
      value: pending ? "—" : gatedCount,
      sub: isLoading ? "loading catalog" : unavailable ? "source offline" : "operational caveats",
      tone: pending ? "neutral" : gatedCount > 0 ? "ember" : "neutral",
      active: maturityFilter === "gated_degraded",
      onSelect: pending
        ? undefined
        : () => setMaturityFilter((prev) => (prev === "gated_degraded" ? "all" : "gated_degraded")),
    },
    {
      id: "cap-shown",
      kicker: "Shown",
      value: pending ? "—" : filtered.length,
      sub: isLoading ? "loading catalog" : unavailable ? "source offline" : "after filter",
      tone: pending ? "neutral" : "violet",
    },
  ];

  const headerBadge = isLoading ? (
    <Badge tone="neutral">Loading</Badge>
  ) : unavailable ? (
    <Badge tone="crit">Offline</Badge>
  ) : (
    <Badge tone="teal">{all.length} capabilities</Badge>
  );

  return (
    <div className="page">
      <StudioHeader
        eyebrow="CATALOG · CAPABILITIES"
        title="Capability Matrix"
        badge={headerBadge}
        description="Reconciled capability catalog tracking maturity, public HTTP and MCP surfaces, proof signals, ownership, known gaps, and linked issues."
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Capability matrix posture" tiles={postureTiles} />
      </div>

      <Panel
        className="flush mt"
        title="Capability catalog"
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
            <p>Loading capability catalog…</p>
          </div>
        ) : unavailable ? (
          <p className="empty">Capability catalog unavailable from this source.</p>
        ) : (
          <>
            <div className="catalog-toolbar">
              <div
                className="catalog-filter-pills"
                role="group"
                aria-label="Filter capabilities by maturity"
              >
                {pills.map((pill) => (
                  <button
                    key={pill.id}
                    type="button"
                    aria-pressed={maturityFilter === pill.id}
                    className={`catalog-pill${maturityFilter === pill.id ? " active" : ""}`}
                    onClick={() => setMaturityFilter(pill.id)}
                  >
                    {pill.label}
                  </button>
                ))}
              </div>
              <div className="searchbox compact">
                <input
                  aria-label="Filter capabilities"
                  placeholder="Filter capabilities…"
                  value={q}
                  onChange={(e) => setQ(e.target.value)}
                />
              </div>
            </div>
            <div
              aria-label="Capability catalog table"
              className="table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl catalog-table">
                <colgroup>
                  <col style={{ width: "24%" }} />
                  <col style={{ width: "20%" }} />
                  <col style={{ width: "23%" }} />
                  <col style={{ width: "9%" }} />
                  <col style={{ width: "14%" }} />
                  <col style={{ width: "10%" }} />
                </colgroup>
                <thead>
                  <tr>
                    <th>Capability</th>
                    <th>Maturity</th>
                    <th>Surfaces</th>
                    <th>Proof</th>
                    <th>Owner</th>
                    <th>Issues</th>
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((r) => (
                    <tr key={r.capability}>
                      <td className="t-name">
                        {r.displayName}
                        <div className="t-mut mono" style={{ fontSize: ".72rem" }}>
                          {r.capability}
                        </div>
                      </td>
                      <td>
                        <Badge tone={MATURITY_TONE[r.maturity] ?? "neutral"}>
                          {maturityLabel(r.maturity)}
                        </Badge>
                        {r.maturityReason ? (
                          <div className="t-mut" style={{ fontSize: ".72rem", marginTop: 4 }}>
                            {r.maturityReason}
                          </div>
                        ) : null}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".72rem" }}>
                        {r.surfaces.length === 0
                          ? "—"
                          : r.surfaces.map((s) => `${s.tool} (${s.kind})`).join(", ")}
                      </td>
                      <td className="t-mut" style={{ fontSize: ".74rem" }}>
                        {r.proofSignals.length}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".72rem" }}>
                        {r.ownerPackage || "—"}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".72rem" }}>
                        {r.linkedIssues.length === 0
                          ? "—"
                          : r.linkedIssues.map((n) => `#${n}`).join(", ")}
                      </td>
                    </tr>
                  ))}
                  {filtered.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="empty">
                        {q !== "" || maturityFilter !== "all"
                          ? "No capabilities match this filter."
                          : "No capabilities from this source."}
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
