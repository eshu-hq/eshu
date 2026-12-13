// pages/vuln/VulnImpactFindingsPanel.tsx
// Cursor-paged affected repositories & services workbench panel backed by
// useKeysetPager (limit=25) with runtime reachability badges and row inspector.

import { useMemo, useState } from "react";
import { Link } from "react-router";

import type { EshuApiClient } from "../../api/client";
import {
  affectedFromModel,
  affectedServicesGraph,
  loadVulnerabilityImpactFindingsPage,
  type VulnImpactFindingRow,
  type VulnImpactFindingsPage,
} from "../../api/vulnerability";
import { Badge, Panel } from "../../components/atoms";
import { GraphCanvas } from "../../components/GraphCanvas";
import type { VulnRow } from "../../console/types";
import { useKeysetPager } from "../cloud/useKeysetPager";

const FINDINGS_PAGE_LIMIT = 25;

function reachabilityTone(value: string | null): "crit" | "warn" | "teal" | "neutral" {
  const norm = (value ?? "").toLowerCase();
  if (norm.includes("active") || norm.includes("deployed") || norm.includes("reachable")) {
    return norm.includes("not_reachable") ? "teal" : "crit";
  }
  if (norm.includes("unknown") || norm.includes("unverified")) return "warn";
  return "neutral";
}

function impactTone(status: string): "teal" | "crit" | "warn" {
  if (status === "not_affected_known_fixed") return "teal";
  if (status === "affected_exact" || status === "vulnerable") return "crit";
  return "warn";
}

function matchesPackageFilter(row: VulnImpactFindingRow, pkgFilter: string): boolean {
  const needle = pkgFilter.trim().toLowerCase();
  if (!needle) return true;
  const pkgId = (row.packageId ?? "").trim().toLowerCase();
  const pkgName = row.packageName.trim().toLowerCase();
  return (pkgId !== "" && pkgId === needle) || pkgName === needle;
}

export function VulnImpactFindingsPanel({
  id,
  client,
  vulnerabilities,
  pkgFilter,
  onClearPkgFilter,
}: {
  readonly id: string;
  readonly client?: EshuApiClient;
  readonly vulnerabilities: readonly VulnRow[];
  readonly pkgFilter: string;
  readonly onClearPkgFilter: () => void;
}): React.JSX.Element {
  const [filterState, setFilterState] = useState<{
    readonly id: string;
    readonly mode: "vulnerable" | "all";
  }>({ id, mode: "vulnerable" });
  if (filterState.id !== id) {
    setFilterState({ id, mode: "vulnerable" });
  }
  const impactFilter = filterState.id === id ? filterState.mode : "vulnerable";

  const pagerScopeKey = `${id}|${pkgFilter}|${client ? "live" : "none"}`;
  const pager = useKeysetPager<string, VulnImpactFindingsPage>({
    enabled: client !== undefined && id.trim() !== "",
    scopeKey: pagerScopeKey,
    load: (cursor, signal) =>
      loadVulnerabilityImpactFindingsPage(client!, id, {
        cursor: cursor ?? undefined,
        limit: FINDINGS_PAGE_LIMIT,
        packageId: pkgFilter || undefined,
        signal,
      }),
    nextCursor: (page) => page.nextCursor,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load supply-chain impact findings",
    resetDataOnReload: true,
  });

  const selectionScope = `${pagerScopeKey}|${pager.pageNumber}|${impactFilter}`;
  const [selected, setSelected] = useState<{
    readonly scope: string;
    readonly findingId: string;
  } | null>(null);
  if (selected !== null && selected.scope !== selectionScope) {
    setSelected(null);
  }
  const activeFindingId =
    selected !== null && selected.scope === selectionScope ? selected.findingId : null;

  const page = pager.page;
  const impactFindings = useMemo(() => page?.rows ?? [], [page]);
  const vulnerableFindings = useMemo(
    () => impactFindings.filter((f) => f.impactStatus !== "not_affected_known_fixed"),
    [impactFindings],
  );
  const patchedFindings = useMemo(
    () => impactFindings.filter((f) => f.impactStatus === "not_affected_known_fixed"),
    [impactFindings],
  );

  const visibleImpactFindings = useMemo(
    () =>
      (impactFilter === "vulnerable" ? vulnerableFindings : impactFindings).filter((f) =>
        matchesPackageFilter(f, pkgFilter),
      ),
    [impactFilter, impactFindings, pkgFilter, vulnerableFindings],
  );

  const liveServices = useMemo(
    () => [
      ...new Set(
        vulnerableFindings.flatMap((f) =>
          f.serviceIds && f.serviceIds.length > 0
            ? [...f.serviceIds]
            : f.serviceName
              ? [f.serviceName]
              : [],
        ),
      ),
    ],
    [vulnerableFindings],
  );
  const services = useMemo(
    () => [...new Set([...affectedFromModel(id, vulnerabilities), ...liveServices])],
    [id, liveServices, vulnerabilities],
  );
  const graph = useMemo(() => affectedServicesGraph(id, services), [id, services]);

  const selectedFinding: VulnImpactFindingRow | null =
    activeFindingId !== null
      ? (visibleImpactFindings.find((row) => row.findingId === activeFindingId) ?? null)
      : null;

  const isPaged = page?.truncated === true || pager.pageNumber > 1;
  const pageQualifier = isPaged ? ` (page ${pager.pageNumber})` : "";
  const showPager = page !== null || pager.error !== null || pager.pageNumber > 1;

  return (
    <Panel
      className="flush"
      title="Affected repositories & services"
      sub={`${vulnerableFindings.length} vulnerable · ${patchedFindings.length} patched${pageQualifier} · ${services.length} services`}
    >
      {services.length > 0 ? <GraphCanvas graph={graph} layout="radial" height={320} /> : null}

      <div className="vuln-findings-body">
        {pager.error ? (
          <div className="vuln-banner vuln-banner-warn" role="alert">
            <span>{pager.error}</span>
          </div>
        ) : null}

        {pager.loading && page === null ? (
          <p className="empty">Loading impact findings (page {pager.pageNumber})…</p>
        ) : impactFindings.length === 0 && !pkgFilter && services.length === 0 && !pager.error ? (
          <p className="empty">
            No affected repositories or services joined from impact findings for this advisory.
          </p>
        ) : impactFindings.length > 0 || pkgFilter !== "" ? (
          <>
            <div className="vuln-filter-bar">
              <div className="vuln-filter-group">
                <button
                  type="button"
                  className={`link-btn ${impactFilter === "vulnerable" ? "active" : ""}`}
                  onClick={() => setFilterState({ id, mode: "vulnerable" })}
                >
                  Vulnerable ({vulnerableFindings.length})
                </button>
                <button
                  type="button"
                  className={`link-btn ${impactFilter === "all" ? "active" : ""}`}
                  onClick={() => setFilterState({ id, mode: "all" })}
                >
                  All findings ({impactFindings.length})
                </button>
                {pkgFilter ? (
                  <button type="button" className="link-btn" onClick={onClearPkgFilter}>
                    Package: {pkgFilter} ×
                  </button>
                ) : null}
              </div>
            </div>

            {visibleImpactFindings.length === 0 ? (
              <p className="t-mut vuln-empty-note">
                {pkgFilter
                  ? `No ${impactFilter === "vulnerable" ? "vulnerable " : ""}repository instances${isPaged ? " in this page" : ""} match package "${pkgFilter}". Clear the package filter or switch to "All findings" to inspect other rows.`
                  : impactFilter === "vulnerable" && patchedFindings.length > 0
                    ? `All ${patchedFindings.length} scanned repository instances in this page are already on a fixed version. Switch to "All findings" to inspect patched repos.`
                    : "No repository instances match the active filters."}
              </p>
            ) : (
              <div className="vuln-table-wrap">
                <table className="tbl vuln-findings-table">
                  <thead>
                    <tr>
                      <th>Repository</th>
                      <th>Installed</th>
                      <th>Status</th>
                      <th>Runtime reachability</th>
                      <th>Priority</th>
                      <th>Inspect</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleImpactFindings.map((f) => {
                      const isSelected = activeFindingId === f.findingId;
                      const toggle = () =>
                        setSelected(
                          isSelected ? null : { scope: selectionScope, findingId: f.findingId },
                        );
                      return (
                        <tr
                          key={f.findingId}
                          className={isSelected ? "vuln-row selected" : "vuln-row"}
                        >
                          <td>
                            <div className="vuln-cell-stack">
                              {f.repositoryId ? (
                                <Link
                                  className="link-btn mono"
                                  to={`/repositories/${encodeURIComponent(f.repositoryId)}/source`}
                                >
                                  {f.repositoryName} ↗
                                </Link>
                              ) : (
                                <span className="mono">{f.repositoryName}</span>
                              )}
                              <small className="t-mut mono">
                                {[f.packageName, f.serviceName ?? f.workloadIds?.[0]]
                                  .filter(Boolean)
                                  .join(" · ")}
                              </small>
                            </div>
                          </td>
                          <td className="mono">{f.observedVersion ?? "—"}</td>
                          <td>
                            <Badge tone={impactTone(f.impactStatus)}>{f.impactStatus}</Badge>
                          </td>
                          <td>
                            {f.runtimeReachability ? (
                              <Badge tone={reachabilityTone(f.runtimeReachability)}>
                                {f.runtimeReachability}
                              </Badge>
                            ) : (
                              <span className="t-mut">—</span>
                            )}
                          </td>
                          <td className="mono">{f.priorityBucket ?? "—"}</td>
                          <td>
                            <button
                              type="button"
                              className="btn-ghost vuln-inspect-btn"
                              aria-pressed={isSelected}
                              onClick={toggle}
                            >
                              {isSelected ? "Hide" : "Inspect"}
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </>
        ) : null}

        {selectedFinding ? (
          <FindingDetailInspector finding={selectedFinding} onClose={() => setSelected(null)} />
        ) : null}

        {showPager ? (
          <nav aria-label="Impact findings pages" className="vuln-pager">
            <span className="t-mut">
              {page
                ? `Page ${pager.pageNumber} · ${page.rows.length} rows${page.truncated ? " · more available" : ""}`
                : `Page ${pager.pageNumber}`}
            </span>
            <div className="vuln-pager-buttons">
              <button
                type="button"
                className="btn-ghost"
                disabled={!pager.canPrev}
                onClick={pager.prev}
              >
                Previous
              </button>
              {pager.error ? (
                <button
                  type="button"
                  className="btn-ghost"
                  disabled={pager.loading}
                  onClick={pager.retry}
                >
                  Retry page
                </button>
              ) : null}
              <button
                type="button"
                className={pager.canNext ? "btn-ghost active" : "btn-ghost"}
                disabled={!pager.canNext}
                onClick={pager.next}
              >
                Next
              </button>
            </div>
          </nav>
        ) : null}
      </div>
    </Panel>
  );
}

function FindingDetailInspector({
  finding,
  onClose,
}: {
  readonly finding: VulnImpactFindingRow;
  readonly onClose: () => void;
}): React.JSX.Element {
  return (
    <aside className="vuln-inspector" data-testid="vuln-finding-inspector">
      <div className="vuln-inspector-head">
        <div>
          <p className="vuln-inspector-kicker">Impact finding detail</p>
          <h4 className="mono">{finding.repositoryName}</h4>
        </div>
        <button type="button" className="btn-ghost" onClick={onClose}>
          Close
        </button>
      </div>
      <dl className="vuln-inspector-fields">
        <div>
          <dt>Finding ID</dt>
          <dd className="mono">{finding.findingId}</dd>
        </div>
        <div>
          <dt>Package &amp; version</dt>
          <dd className="mono">
            {finding.packageName} · installed {finding.observedVersion ?? "—"}
            {finding.fixedVersion ? ` → fix ${finding.fixedVersion}` : ""}
          </dd>
        </div>
        <div>
          <dt>Impact status</dt>
          <dd>{finding.impactStatus}</dd>
        </div>
        <div>
          <dt>Runtime reachability</dt>
          <dd>{finding.runtimeReachability ?? "—"}</dd>
        </div>
        <div>
          <dt>Priority</dt>
          <dd className="mono">
            {finding.priorityBucket ?? "—"}
            {finding.priorityScore != null ? ` (score ${finding.priorityScore})` : ""}
          </dd>
        </div>
        {finding.serviceIds && finding.serviceIds.length > 0 ? (
          <div>
            <dt>Services</dt>
            <dd className="mono">{finding.serviceIds.join(", ")}</dd>
          </div>
        ) : finding.serviceName ? (
          <div>
            <dt>Service / workload</dt>
            <dd className="mono">{finding.serviceName}</dd>
          </div>
        ) : null}
        {finding.workloadIds && finding.workloadIds.length > 0 ? (
          <div>
            <dt>Workloads</dt>
            <dd className="mono">{finding.workloadIds.join(", ")}</dd>
          </div>
        ) : null}
        {finding.environments && finding.environments.length > 0 ? (
          <div>
            <dt>Environments</dt>
            <dd className="mono">{finding.environments.join(", ")}</dd>
          </div>
        ) : null}
        {finding.imageRef ? (
          <div>
            <dt>Image reference</dt>
            <dd className="mono">{finding.imageRef}</dd>
          </div>
        ) : null}
        {finding.subjectDigest ? (
          <div>
            <dt>Subject digest</dt>
            <dd className="mono">{finding.subjectDigest}</dd>
          </div>
        ) : null}
      </dl>
    </aside>
  );
}
