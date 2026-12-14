// pages/service-report/ServiceReportGapsTab.tsx
// Tab 3 (lazy): Evidence Gaps & Raw Sections. Zero-useEffect: coverage gaps
// derive from the packet through this tab's own gated instance of
// useServiceReportPacket, so the tab issues zero requests while inactive and
// reuses the same stale-clearing Retry recovery. Raw sections render the
// packet's bounded counts and route citations verbatim.

import { useState } from "react";

import { useServiceReportPacket } from "./useServiceReportPacket";
import type { EshuApiClient } from "../../api/client";

export interface ServiceReportGapsTabProps {
  readonly active: boolean;
  readonly client?: EshuApiClient;
  readonly serviceId?: string;
  readonly serviceName: string;
}

export function ServiceReportGapsTab({
  active,
  client,
  serviceId,
  serviceName,
}: ServiceReportGapsTabProps): React.JSX.Element {
  const [nonce, setNonce] = useState(0);
  const packet = useServiceReportPacket(client, serviceName, active, nonce, serviceId);
  const result = packet.result;

  if (client === undefined) {
    return <p className="srp-muted">Connect to an Eshu API to inspect evidence gaps.</p>;
  }
  if (serviceName.trim().length === 0) {
    return <p className="srp-muted">Choose a service above to inspect its evidence gaps.</p>;
  }
  if (packet.loading && result === null) {
    return (
      <div className="srp-state" role="status">
        <strong>Loading evidence gaps…</strong>
        <p className="srp-muted">Deriving coverage gaps for {serviceName.trim()}.</p>
      </div>
    );
  }
  if (packet.error !== null && result === null) {
    return (
      <div className="srp-state srp-error" role="alert" data-testid="srp-gaps-error">
        <strong>Gaps unavailable</strong>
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
    return (
      <div className="srp-state srp-error" role="alert" data-testid="srp-gaps-error">
        <strong>
          {result.error.code}: {result.error.message}
        </strong>
        <p>No gap content is shown because the investigation route did not return a packet.</p>
        <button className="btn" onClick={() => setNonce((value) => value + 1)} type="button">
          Retry
        </button>
      </div>
    );
  }

  const { coverage } = result.investigation;
  const gaps = gapRows(result.investigation, result.contextPath, result.storyPath);

  return (
    <div data-testid="srp-gaps-tab">
      <div className="srp-grid">
        <section className="srp-section" aria-label="Evidence gaps" data-testid="srp-gaps">
          <h3>Evidence gaps</h3>
          {gaps.length === 0 ? (
            <p className="srp-muted">No gaps reported: coverage is complete with no truncation.</p>
          ) : (
            <div className="srp-list">
              {gaps.map((gap) => (
                <article key={gap.title}>
                  <strong>{gap.title}</strong>
                  <p>{gap.detail}</p>
                </article>
              ))}
            </div>
          )}
        </section>

        <section className="srp-section" aria-label="Raw packet sections">
          <h3>Raw packet sections</h3>
          <div className="srp-list">
            <article>
              <strong>Coverage</strong>
              <p>{coverage.reason}</p>
              <small className="mono">
                state={coverage.state} repos={coverage.repositoryCount} with_evidence=
                {coverage.repositoriesWithEvidence} truncated={String(coverage.truncated)}
              </small>
            </article>
            <article>
              <strong>Packet size</strong>
              <p>
                {result.investigation.evidenceFamilies.length} families,{" "}
                {result.investigation.findings.length} findings,{" "}
                {result.investigation.repositories.length} repositories,{" "}
                {result.investigation.nextCalls.length} suggested calls.
              </p>
            </article>
            {result.storyPath.length > 0 ? (
              <article>
                <strong>Service story citation</strong>
                <small className="mono">{result.storyPath}</small>
              </article>
            ) : null}
            {result.contextPath.length > 0 ? (
              <article>
                <strong>Service context citation</strong>
                <small className="mono">{result.contextPath}</small>
              </article>
            ) : null}
          </div>
        </section>
      </div>
      {packet.loading ? <p className="srp-muted">Reloading packet…</p> : null}
    </div>
  );
}

function gapRows(
  investigation: {
    readonly coverage: {
      readonly reason: string;
      readonly state: string;
      readonly truncated: boolean;
    };
    readonly evidenceFamilies: readonly string[];
    readonly findings: readonly { readonly summary: string }[];
    readonly nextCalls: readonly unknown[];
    readonly repositories: readonly unknown[];
  },
  contextPath: string,
  storyPath: string,
): readonly { readonly detail: string; readonly title: string }[] {
  const gaps: { readonly detail: string; readonly title: string }[] = [];
  if (investigation.coverage.state.trim().toLowerCase() !== "complete") {
    gaps.push({
      detail: investigation.coverage.reason,
      title: `Coverage: ${investigation.coverage.state || "unknown"}`,
    });
  }
  if (investigation.coverage.truncated) {
    gaps.push({
      detail:
        "The server capped the packet: repositories render at most 50 rows and dependent reads ran under their own bounds. Paginate the Packet tab lists for the full returned set.",
      title: "Packet truncated at server bounds",
    });
  }
  if (investigation.evidenceFamilies.length === 0) {
    gaps.push({
      detail: "No evidence families were found, so findings carry no family provenance.",
      title: "No evidence families",
    });
  }
  const bounded = investigation.findings.filter((finding) => finding.summary.includes("(bounded)"));
  if (bounded.length > 0) {
    gaps.push({
      detail: `${bounded.length} finding summaries carry a (bounded) suffix: counts behind them hit a server read bound.`,
      title: "Bounded finding counts",
    });
  }
  if (contextPath.length === 0 && storyPath.length === 0) {
    gaps.push({
      detail:
        "The packet carries no dossier citations, so drilldown routes cannot be verified from this packet.",
      title: "No dossier citations",
    });
  }
  return gaps;
}
