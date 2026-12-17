// pages/service-report/ServiceReportPacketTab.tsx
// Tab 1 (default): Investigation Packet & Citations. Zero-useEffect: the
// packet loads through useServiceReportPacket gated on the active flag, so
// this tab issues zero requests while another tab is selected. Findings,
// repositories, and suggested investigations paginate client-side; a failed
// refetch clears stale rows (resetDataOnReload) and offers Retry recovery.

import { useState } from "react";
import { Link } from "react-router";

import {
  clampPage,
  pageRange,
  pageSlice,
  SERVICE_REPORT_CALLS_PAGE_SIZE,
  SERVICE_REPORT_FINDINGS_PAGE_SIZE,
  SERVICE_REPORT_REPOS_PAGE_SIZE,
} from "./serviceReportPaging";
import { useServiceReportPacket } from "./useServiceReportPacket";
import type { EshuApiClient } from "../../api/client";
import type { ServiceInvestigation } from "../../api/serviceInvestigation";
import { Badge, FreshDot, Panel, StatTile, TruthChip } from "../../components/atoms";
import {
  parseAmbiguousServiceError,
  StudioAmbiguousPicker,
  type AmbiguousServiceCandidate,
} from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { uiFresh, uiTruth } from "../../console/types";

type NextCall = ServiceInvestigation["nextCalls"][number];

export interface ServiceReportPacketTabProps {
  readonly active: boolean;
  readonly client?: EshuApiClient;
  readonly onSelectCandidate?: (candidate: AmbiguousServiceCandidate) => void;
  readonly serviceId?: string;
  readonly serviceName: string;
}

export function ServiceReportPacketTab({
  active,
  client,
  onSelectCandidate,
  serviceId,
  serviceName,
}: ServiceReportPacketTabProps): React.JSX.Element {
  const [nonce, setNonce] = useState(0);
  const [findingsPage, setFindingsPage] = useState(1);
  const [reposPage, setReposPage] = useState(1);
  const [callsPage, setCallsPage] = useState(1);
  const [prevService, setPrevService] = useState(serviceName);

  // Render-time sync for route-driven service changes: reset client-side
  // pagination so a new service never opens on a stale page.
  if (prevService !== serviceName) {
    setPrevService(serviceName);
    setFindingsPage(1);
    setReposPage(1);
    setCallsPage(1);
  }

  const packet = useServiceReportPacket(client, serviceName, active, nonce, serviceId);
  const result = packet.result;

  if (client === undefined) {
    return <p className="srp-muted">Connect to an Eshu API to open service reports.</p>;
  }
  if (serviceName.trim().length === 0) {
    return <p className="srp-muted">Choose a service above to open its investigation packet.</p>;
  }
  if (packet.loading && result === null) {
    return (
      <div className="srp-state" role="status">
        <strong>Loading investigation packet…</strong>
        <p className="srp-muted">Reading the bounded packet for {serviceName.trim()}.</p>
      </div>
    );
  }
  if (packet.error !== null && result === null) {
    return (
      <div className="srp-state srp-error" role="alert" data-testid="srp-packet-error">
        <strong>Packet unavailable</strong>
        <p>{packet.error}</p>
        <p className="srp-muted">Prior rows were cleared; retry to reload the packet.</p>
        <button className="btn" onClick={() => setNonce((value) => value + 1)} type="button">
          Retry
        </button>
      </div>
    );
  }
  if (result === null) {
    return <p className="srp-muted">No packet loaded for this service yet.</p>;
  }
  if (result.error !== null) {
    const ambiguous = parseAmbiguousServiceError(result.error, serviceName);
    if (ambiguous !== null && ambiguous.candidates.length > 0 && onSelectCandidate !== undefined) {
      return (
        <StudioAmbiguousPicker
          candidates={ambiguous.candidates}
          onRetry={() => setNonce((value) => value + 1)}
          onSelect={onSelectCandidate}
          selector={ambiguous.selector}
          truncated={ambiguous.truncated}
        />
      );
    }
    return (
      <div className="srp-state srp-error" role="alert" data-testid="srp-packet-error">
        <strong>{`${result.error.code}: ${result.error.message}`}</strong>
        <p>No report content is shown because the investigation route did not return a packet.</p>
        <button className="btn" onClick={() => setNonce((value) => value + 1)} type="button">
          Retry
        </button>
      </div>
    );
  }

  const { investigation, storyPath, truth } = result;
  const findingsTotal = investigation.findings.length;
  const reposTotal = investigation.repositories.length;
  const callsTotal = dedupeCalls(investigation.nextCalls).length;
  const findingsPageClamped = clampPage(
    findingsPage,
    findingsTotal,
    SERVICE_REPORT_FINDINGS_PAGE_SIZE,
  );
  const reposPageClamped = clampPage(reposPage, reposTotal, SERVICE_REPORT_REPOS_PAGE_SIZE);
  const callsPageClamped = clampPage(callsPage, callsTotal, SERVICE_REPORT_CALLS_PAGE_SIZE);

  return (
    <div className="srp-tab-body" data-testid="srp-packet-tab">
      <div className="grid g-4">
        <StatTile
          color="var(--teal)"
          label="Coverage"
          sub={
            investigation.coverage.truncated
              ? "bounded by server limit"
              : `${investigation.evidenceFamilies.length} evidence famil${investigation.evidenceFamilies.length === 1 ? "y" : "ies"}`
          }
          value={coverageLabel(investigation.coverage.state)}
        />
        <StatTile
          color="var(--ember)"
          label="Findings"
          sub="across evidence families"
          value={findingsTotal}
        />
        <StatTile
          color="var(--violet)"
          label="Repos in scope"
          sub={`${investigation.coverage.repositoriesWithEvidence} of ${investigation.coverage.repositoryCount} with evidence`}
          value={investigation.coverage.repositoryCount}
        />
        <StatTile
          color="var(--med)"
          label="Suggested next"
          sub="follow-up investigations"
          value={callsTotal}
        />
      </div>

      <Panel
        action={
          <div className="srp-truth" style={{ marginBottom: 0 }}>
            {truth === null ? (
              <Badge tone="warn">truth unavailable</Badge>
            ) : (
              <>
                {truth.capability ? <span className="mono">{truth.capability}</span> : null}
                <TruthChip level={uiTruth(truth.level)} />
                <FreshDot state={uiFresh(truth.freshness.state)} />
              </>
            )}
          </div>
        }
        sub={
          storyPath ? `Source: ${storyPath}` : `GET /api/v0/investigations/services/${serviceName}`
        }
        title="Investigation Packet & Citations"
      >
        <Coverage investigation={investigation} />

        {hasReportEvidence(investigation) ? (
          <div className="srp-grid">
            <section className="srp-section" aria-label="Evidence families">
              <h3>What Eshu checked</h3>
              {investigation.evidenceFamilies.length === 0 ? (
                <p className="srp-muted">No evidence families reported.</p>
              ) : (
                <div className="srp-chip-row">
                  {investigation.evidenceFamilies.map((family) => (
                    <span key={family}>{humanLabel(family)}</span>
                  ))}
                </div>
              )}
            </section>

            <section className="srp-section" aria-label="Findings" data-testid="srp-findings">
              <h3>What it found</h3>
              {findingsTotal === 0 ? (
                <p className="srp-muted">No findings returned.</p>
              ) : (
                <>
                  <div className="srp-list">
                    {pageSlice(
                      investigation.findings,
                      findingsPageClamped,
                      SERVICE_REPORT_FINDINGS_PAGE_SIZE,
                    ).map((finding) => (
                      <article key={`${finding.family}:${finding.path}:${finding.summary}`}>
                        <strong>{humanLabel(finding.family)}</strong>
                        <p>{finding.summary}</p>
                        {finding.path.length > 0 ? (
                          <small className="mono">{finding.path}</small>
                        ) : null}
                      </article>
                    ))}
                  </div>
                  <Pager
                    range={pageRange(
                      findingsPageClamped,
                      SERVICE_REPORT_FINDINGS_PAGE_SIZE,
                      findingsTotal,
                    )}
                    onPrev={() => setFindingsPage(findingsPageClamped - 1)}
                    onNext={() => setFindingsPage(findingsPageClamped + 1)}
                    prevDisabled={findingsPageClamped <= 1}
                    nextDisabled={
                      findingsPageClamped * SERVICE_REPORT_FINDINGS_PAGE_SIZE >= findingsTotal
                    }
                  />
                </>
              )}
            </section>

            <section
              className="srp-section"
              aria-label="Repositories in scope"
              data-testid="srp-repositories"
            >
              <h3>Repos in scope</h3>
              {reposTotal === 0 ? (
                <p className="srp-muted">No repositories in scope.</p>
              ) : (
                <>
                  <div className="srp-list">
                    {pageSlice(
                      investigation.repositories,
                      reposPageClamped,
                      SERVICE_REPORT_REPOS_PAGE_SIZE,
                    ).map((repository, index) => (
                      <article key={`${repository.name}:${index}`}>
                        <strong>{repository.name}</strong>
                        <p>{humanList(repository.roles) || "Evidence repository"}</p>
                        {repository.evidenceFamilies.length > 0 ? (
                          <small>{humanList(repository.evidenceFamilies)}</small>
                        ) : null}
                      </article>
                    ))}
                  </div>
                  <Pager
                    range={pageRange(reposPageClamped, SERVICE_REPORT_REPOS_PAGE_SIZE, reposTotal)}
                    onPrev={() => setReposPage(reposPageClamped - 1)}
                    onNext={() => setReposPage(reposPageClamped + 1)}
                    prevDisabled={reposPageClamped <= 1}
                    nextDisabled={reposPageClamped * SERVICE_REPORT_REPOS_PAGE_SIZE >= reposTotal}
                  />
                </>
              )}
            </section>

            <SuggestedInvestigations
              calls={investigation.nextCalls}
              page={callsPageClamped}
              serviceName={serviceName}
              onPage={(next) => setCallsPage(next)}
            />
          </div>
        ) : (
          <div className="srp-state" role="status">
            <strong>No investigation evidence for this service.</strong>
            <p>The report route returned a packet with no findings, families, or scope to show.</p>
          </div>
        )}
      </Panel>
    </div>
  );
}

function Coverage({
  investigation,
}: {
  readonly investigation: ServiceInvestigation;
}): React.JSX.Element {
  const { coverage } = investigation;
  return (
    <section className="srp-coverage" aria-label="Coverage">
      <div className="srp-coverage-head">
        <Badge tone={coverageTone(coverage.state)}>{coverageLabel(coverage.state)}</Badge>
        {coverage.truncated ? <Badge tone="warn">truncated</Badge> : null}
      </div>
      <p>{coverage.reason}</p>
      <p className="srp-muted">
        {coverage.repositoriesWithEvidence} of {coverage.repositoryCount} repositories carried
        evidence.
      </p>
    </section>
  );
}

function SuggestedInvestigations({
  calls,
  onPage,
  page,
  serviceName,
}: {
  readonly calls: ServiceInvestigation["nextCalls"];
  readonly onPage: (next: number) => void;
  readonly page: number;
  readonly serviceName: string;
}): React.JSX.Element {
  const deduped = dedupeCalls(calls);
  return (
    <section
      className="srp-section"
      data-testid="suggested-investigations"
      aria-label="Suggested investigations"
    >
      <h3>Suggested investigations</h3>
      {deduped.length === 0 ? (
        <p className="srp-muted">No suggested investigations returned.</p>
      ) : (
        <>
          <div className="srp-list">
            {pageSlice(deduped, page, SERVICE_REPORT_CALLS_PAGE_SIZE).map((call) => {
              const href = investigationDestination(call, serviceName);
              return (
                <article key={`${call.tool}:${JSON.stringify(call.arguments)}`}>
                  {href !== null ? (
                    <Link className="link-btn" to={href}>
                      {call.reason}
                    </Link>
                  ) : (
                    <strong>{call.reason}</strong>
                  )}
                  <p>{humanToolLabel(call.tool)}</p>
                  <small className="mono">{argumentSummary(call.arguments)}</small>
                  {href === null ? (
                    <small className="srp-muted">No console destination for this tool yet.</small>
                  ) : null}
                </article>
              );
            })}
          </div>
          <Pager
            range={pageRange(page, SERVICE_REPORT_CALLS_PAGE_SIZE, deduped.length)}
            onPrev={() => onPage(page - 1)}
            onNext={() => onPage(page + 1)}
            prevDisabled={page <= 1}
            nextDisabled={page * SERVICE_REPORT_CALLS_PAGE_SIZE >= deduped.length}
          />
        </>
      )}
    </section>
  );
}

function Pager({
  nextDisabled,
  onNext,
  onPrev,
  prevDisabled,
  range,
}: {
  readonly nextDisabled: boolean;
  readonly onNext: () => void;
  readonly onPrev: () => void;
  readonly prevDisabled: boolean;
  readonly range: string;
}): React.JSX.Element {
  if (prevDisabled && nextDisabled) {
    return <p className="srp-muted srp-page-range">{range}</p>;
  }
  return (
    <div className="srp-pager">
      <button className="btn ghost" disabled={prevDisabled} onClick={onPrev} type="button">
        Previous
      </button>
      <span className="srp-muted">{range}</span>
      <button className="btn ghost" disabled={nextDisabled} onClick={onNext} type="button">
        Next
      </button>
    </div>
  );
}

// investigationDestination maps a recommended next call onto a console route,
// returning null when no destination is known or the required input is missing.
function investigationDestination(call: NextCall, serviceName: string): string | null {
  const name = firstString(call.arguments.workload_id, call.arguments.service_name, serviceName);
  if (name.length === 0) {
    return null;
  }
  if (call.tool === "get_service_story") {
    return `/service-story/${encodeURIComponent(name)}`;
  }
  return null;
}

function firstString(...values: readonly unknown[]): string {
  for (const value of values) {
    if (typeof value === "string" && value.trim().length > 0) {
      return value.trim();
    }
  }
  return "";
}

function hasReportEvidence(investigation: ServiceInvestigation): boolean {
  return (
    investigation.coverage.repositoryCount > 0 ||
    investigation.evidenceFamilies.length > 0 ||
    investigation.findings.length > 0 ||
    investigation.nextCalls.length > 0 ||
    investigation.repositories.length > 0
  );
}

function dedupeCalls(calls: ServiceInvestigation["nextCalls"]): ServiceInvestigation["nextCalls"] {
  const seen = new Set<string>();
  return calls.filter((call) => {
    const key = `${call.tool}:${JSON.stringify(call.arguments)}`;
    if (seen.has(key)) {
      return false;
    }
    seen.add(key);
    return true;
  });
}

function argumentSummary(argumentsValue: Record<string, unknown>): string {
  const summary = Object.entries(argumentsValue)
    .map(([key, value]) => `${key}: ${String(value)}`)
    .join(", ");
  return summary.length > 0 ? summary : "No extra arguments";
}

function coverageTone(state: string): "teal" | "warn" | "neutral" {
  const normalized = state.trim().toLowerCase();
  if (normalized === "complete") {
    return "teal";
  }
  if (normalized === "partial") {
    return "warn";
  }
  return "neutral";
}

function coverageLabel(state: string): string {
  const normalized = state.trim().toLowerCase();
  if (normalized === "complete") {
    return "Complete";
  }
  if (normalized === "partial") {
    return "Partial";
  }
  return "Unknown";
}

function humanToolLabel(tool: string): string {
  const labels: Record<string, string> = {
    get_code_relationship_story: "Code relationship story",
    get_relationship_evidence: "Relationship evidence",
    get_service_context: "Service context",
    get_service_story: "Service story",
    investigate_service: "Service investigation",
    trace_deployment_chain: "Deployment chain",
  };
  return labels[tool] ?? humanLabel(tool);
}

function humanList(values: readonly string[]): string {
  return values
    .map(humanLabel)
    .filter((value) => value.length > 0)
    .join(", ");
}

function humanLabel(value: string): string {
  return value
    .replace(/_/g, " ")
    .replace(/\b\w/g, (letter) => letter.toUpperCase())
    .replace(/\bApi\b/g, "API")
    .replace(/\bMcp\b/g, "MCP")
    .replace(/\bEcs\b/g, "ECS")
    .replace(/\bEks\b/g, "EKS");
}
