// pages/findings/FindingsWorklistTab.tsx
// Tab 1 (Unified Worklist) — preserves the exact route-catalog sibling selector
// contract (.findings-summary[data-source-ready="true"] ~ .panel [data-finding-row]
// and [data-authoritative-empty="true"] = "No findings from this source.") and
// all FindingsPage.test.tsx contracts, with lightweight category/text filtering.

import { useState } from "react";
import { Link } from "react-router";

import type { SectionProvenance } from "../../api/eshuConsoleLive";
import { vulnerabilityRowKey } from "../../api/eshuConsoleVulnerabilities";
import { AsyncStateGuard } from "../../components/AsyncStateGuard";
import { Badge, Panel, StatTile, TruthChip } from "../../components/atoms";
import { uiTruth, type ConsoleModel, type FindingRow, type VulnRow } from "../../console/types";
import { codeGraphHref } from "../deadCodePresentation";

interface FindingsWorklistTabProps {
  readonly inRouter: boolean;
  readonly model: ConsoleModel;
}

export function FindingsWorklistTab({
  inRouter,
  model,
}: FindingsWorklistTabProps): React.JSX.Element {
  const [typeFilter, setTypeFilter] = useState<string>("all");
  const [searchText, setSearchText] = useState<string>("");

  const rows = worklistRows(model);
  const byType = new Map<string, number>();
  rows.forEach((row) => byType.set(row.type, (byType.get(row.type) ?? 0) + 1));

  const qLower = searchText.trim().toLowerCase();
  const filteredRows = rows.filter((row) => {
    if (typeFilter !== "all" && row.type !== typeFilter) return false;
    if (qLower) {
      const hay =
        `${row.title} ${row.detail} ${row.entity} ${row.type} ${row.source}`.toLowerCase();
      if (!hay.includes(qLower)) return false;
    }
    return true;
  });
  const isFiltered = typeFilter !== "all" || qLower !== "";

  const findingsProv = model.provenance.findings ?? (model.source === "demo" ? "demo" : "loading");
  const vulnProv =
    model.provenance.vulnerabilities ?? (model.source === "demo" ? "demo" : "loading");
  const provenance = combinedWorklist(findingsProv, vulnProv);
  const partialFailure = partialFailureMessage(findingsProv, vulnProv);
  const loadingNotice = partialLoadingMessage(findingsProv, vulnProv);
  const allSourcesReady = isReady(findingsProv) && isReady(vulnProv);
  const vulnerabilityPagesPartial = Object.values(model.vulnerabilityPages ?? {}).some(
    (page) => page.truncated,
  );

  return (
    <div className="findings-worklist-body" data-testid="findings-worklist-tab">
      <div
        aria-label="Findings source status"
        className="grid g-4 findings-summary"
        data-findings-state={findingsProv}
        data-row-count={rows.length}
        data-source-ready={allSourcesReady}
        data-vulnerabilities-state={vulnProv}
      >
        <StatTile
          color="var(--ember)"
          label={vulnerabilityPagesPartial ? "Findings in initial pages" : "Open findings"}
          sub={combinedCountSub(
            findingsProv,
            vulnProv,
            model.source === "live" ? "live worklist rows" : "demo",
          )}
          value={allSourcesReady ? rows.length : "—"}
        />
        <StatTile
          color="var(--violet)"
          label="Dead code"
          sub={sourceCountSub(findingsProv, "graph-backed candidates")}
          value={isReady(findingsProv) ? (byType.get("Dead code") ?? 0) : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Vulnerability"
          sub={sourceCountSub(vulnProv, "reachable advisories")}
          value={isReady(vulnProv) ? (byType.get("Vulnerability") ?? 0) : "—"}
        />
        <StatTile
          color="var(--blue)"
          label="Types"
          sub={combinedCountSub(findingsProv, vulnProv, "distinct categories")}
          value={allSourcesReady ? byType.size : "—"}
        />
      </div>

      {vulnerabilityPagesPartial ? (
        <p role="status">
          Vulnerability rows here cover the initial exact and derived pages only.{" "}
          {inRouter ? (
            <Link to="/vulnerabilities">Browse all reachable finding pages</Link>
          ) : (
            <span>Browse all reachable finding pages</span>
          )}
          .
        </p>
      ) : null}

      <Panel
        action={
          rows.length > 0 ? (
            <div className="findings-worklist-controls">
              <input
                aria-label="Filter worklist findings"
                className="popover-input"
                onChange={(e) => setSearchText(e.target.value)}
                placeholder="Filter worklist…"
                type="search"
                value={searchText}
              />
              <select
                aria-label="Filter worklist category"
                className="popover-input"
                onChange={(e) => setTypeFilter(e.target.value)}
                value={typeFilter}
              >
                <option value="all">All categories</option>
                {Array.from(byType.keys()).map((kind) => (
                  <option key={kind} value={kind}>
                    {kind}
                  </option>
                ))}
              </select>
            </div>
          ) : null
        }
        className="flush mt"
        title="Unified worklist"
      >
        {partialFailure ? (
          <p className="src-err" role="alert">
            {partialFailure}
          </p>
        ) : null}
        {loadingNotice ? (
          <p className="empty-note" role="status">
            {loadingNotice}
          </p>
        ) : null}
        <AsyncStateGuard label="findings" provenance={provenance}>
          <div className="table-scroll">
            <table className="tbl findings-table">
              <thead>
                <tr>
                  <th>Finding</th>
                  <th>Type</th>
                  <th>Entity</th>
                  <th>Source</th>
                  <th>Truth</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {filteredRows.map((row) => (
                  <tr data-finding-row key={row.id}>
                    <td style={{ maxWidth: 460 }}>
                      <div className="cell-stack">
                        <span style={{ color: "var(--bone)", fontWeight: 600 }}>{row.title}</span>
                        <small>{row.detail}</small>
                      </div>
                    </td>
                    <td>
                      <Badge tone={row.type === "Vulnerability" ? "crit" : "neutral"}>
                        {row.type}
                      </Badge>
                    </td>
                    <td className="t-name" style={{ fontSize: ".8rem" }}>
                      {row.entity}
                    </td>
                    <td className="t-mut mono" style={{ fontSize: ".76rem" }}>
                      {row.source}
                    </td>
                    <td>
                      <TruthChip level={row.truth} />
                    </td>
                    <td>
                      <div className="row findings-worklist-actions">
                        {row.actions.map((action) =>
                          inRouter ? (
                            <Link className="btn-ghost" key={action.label} to={action.to}>
                              {action.label}
                            </Link>
                          ) : (
                            <span className="btn-ghost" key={action.label}>
                              {action.label}
                            </span>
                          ),
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
                {filteredRows.length === 0 ? (
                  <tr>
                    <td
                      className="empty"
                      colSpan={6}
                      data-authoritative-empty={!isFiltered && !partialFailure && allSourcesReady}
                    >
                      {isFiltered
                        ? "No worklist findings matched the active filter."
                        : partialFailure
                          ? "No findings from the available source."
                          : "No findings from this source."}
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        </AsyncStateGuard>
      </Panel>
    </div>
  );
}

interface WorklistAction {
  readonly label: string;
  readonly to: string;
}

interface WorklistRow {
  readonly actions: readonly WorklistAction[];
  readonly detail: string;
  readonly entity: string;
  readonly id: string;
  readonly source: string;
  readonly title: string;
  readonly truth: "exact" | "derived" | "inferred";
  readonly type: string;
}

function worklistRows(model: ConsoleModel): readonly WorklistRow[] {
  return [...model.findings.map(findingRow), ...model.vulnerabilities.map(vulnerabilityRow)];
}

function findingRow(finding: FindingRow): WorklistRow {
  const actions: WorklistAction[] = [];
  if (finding.type === "Dead code") {
    actions.push({ label: "Open graph", to: codeGraphHref(finding) });
    if (finding.filePath) {
      actions.push({
        label: "Filter dead code",
        to: `/dead-code?q=${encodeURIComponent(finding.filePath)}`,
      });
    }
  }
  if (finding.entity) {
    actions.push({
      label: "Explore entity",
      to: `/explorer?q=${encodeURIComponent(finding.entity)}`,
    });
  }
  return {
    actions,
    detail: finding.detail,
    entity: finding.entity,
    id: finding.id,
    source: findingSource(finding),
    title: finding.title,
    truth: uiTruth(finding.truth),
    type: finding.type,
  };
}

function vulnerabilityRow(vulnerability: VulnRow): WorklistRow {
  const primaryEntity = vulnerability.services[0] ?? "service not resolved";
  const detail = `${vulnerability.package} · CVSS ${vulnerability.cvss}${vulnerability.fixedVersion ? ` · fix ${vulnerability.fixedVersion}` : ""}`;
  const actions: WorklistAction[] = [
    { label: "Open CVE", to: `/vulnerabilities/${encodeURIComponent(vulnerability.id)}` },
  ];
  if (primaryEntity !== "service not resolved") {
    actions.push({
      label: "Explore entity",
      to: `/explorer?q=${encodeURIComponent(primaryEntity)}`,
    });
  }
  return {
    actions,
    detail,
    entity: primaryEntity,
    id: `vulnerability:${vulnerabilityRowKey(vulnerability)}`,
    source: "GET /api/v0/supply-chain/impact/findings",
    title: `${vulnerability.id} · ${vulnerability.package}`,
    truth: "derived",
    type: "Vulnerability",
  };
}

function findingSource(finding: FindingRow): string {
  if (finding.type === "Dead code") return "POST /api/v0/code/dead-code";
  if (finding.type === "Vulnerability") return "GET /api/v0/supply-chain/impact/findings";
  return "live graph finding row";
}

function combinedWorklist(a: SectionProvenance, b: SectionProvenance): SectionProvenance {
  if (a === "unavailable" && b === "unavailable") return "unavailable";
  if (isReady(a) || isReady(b)) return "live";
  if (a === "loading" || b === "loading") return "loading";
  return "live";
}

function partialFailureMessage(a: SectionProvenance, b: SectionProvenance): string {
  if (a === "unavailable" && isReady(b)) {
    return "Dead-code findings are unavailable; reachable vulnerability results remain visible.";
  }
  if (b === "unavailable" && isReady(a)) {
    return "Reachable vulnerability findings are unavailable; dead-code results remain visible.";
  }
  return "";
}

function partialLoadingMessage(a: SectionProvenance, b: SectionProvenance): string {
  if (a === "loading" && isReady(b)) {
    return "Dead-code findings are still loading; available vulnerability results remain visible.";
  }
  if (b === "loading" && isReady(a)) {
    return "Reachable vulnerability findings are still loading; available dead-code results remain visible.";
  }
  return "";
}

function isReady(provenance: SectionProvenance): boolean {
  return provenance === "live" || provenance === "empty" || provenance === "demo";
}

function sourceCountSub(provenance: SectionProvenance, readyLabel: string): string {
  if (provenance === "loading") return "source still loading";
  if (provenance === "unavailable") return "source unavailable";
  return readyLabel;
}

function combinedCountSub(a: SectionProvenance, b: SectionProvenance, readyLabel: string): string {
  if (a === "unavailable" || b === "unavailable") return "incomplete source coverage";
  if (a === "loading" || b === "loading") return "sources still loading";
  return readyLabel;
}
