// pages/service-report/ServiceReportContextTab.tsx
// Tab 2 (lazy): Runtime Context & Infrastructure. Zero-useEffect: loads via
// useAsyncResource gated on `active`, applying Go's server-side bounds
// (downstream_read_limit=25, evidence_detail=handles). Explicitly surfaces
// route errors (with Retry), partial_reasons, limitations, and result_limits
// caps so degraded or truncated context reads never look complete.

import { useState } from "react";

import { clampPage, pageRange, pageSlice } from "./serviceReportPaging";
import type { EshuApiClient } from "../../api/client";
import {
  loadServiceReportContext,
  SERVICE_CONTEXT_PAGE_SIZE,
} from "../../api/serviceReportContext";
import { Badge, FreshDot, Panel, StatTile, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ServiceReportContextTabProps {
  readonly active: boolean;
  readonly client?: EshuApiClient;
  readonly serviceName: string;
}

export function ServiceReportContextTab({
  active,
  client,
  serviceName,
}: ServiceReportContextTabProps): React.JSX.Element {
  const [nonce, setNonce] = useState(0);
  const [infraPage, setInfraPage] = useState(1);
  const [cloudPage, setCloudPage] = useState(1);
  const [prevService, setPrevService] = useState(serviceName);

  if (prevService !== serviceName) {
    setPrevService(serviceName);
    setInfraPage(1);
    setCloudPage(1);
  }

  const trimmed = serviceName.trim();
  const enabled = active && client !== undefined && trimmed.length > 0;
  const resource = useAsyncResource(
    async (signal) => {
      if (client === undefined) {
        throw new Error("Connect to an Eshu API to read runtime context.");
      }
      return loadServiceReportContext(client, trimmed, signal);
    },
    [client, trimmed, nonce],
    {
      enabled,
      fallbackError: "Service runtime context is unavailable.",
      initialLoading: enabled,
      resetDataOnReload: true,
    },
  );
  const context =
    resource.data !== null && resource.data.requestedServiceName === trimmed ? resource.data : null;

  if (client === undefined) {
    return <p className="srp-muted">Connect to an Eshu API to read runtime context.</p>;
  }
  if (trimmed.length === 0) {
    return <p className="srp-muted">Choose a service above to read its runtime context.</p>;
  }
  if (resource.loading && context === null) {
    return (
      <div className="srp-state" role="status">
        <strong>Loading runtime context…</strong>
        <p className="srp-muted">Reading the bounded context dossier for {trimmed}.</p>
      </div>
    );
  }
  if (resource.error !== null && context === null) {
    return (
      <div className="srp-state srp-error" role="alert" data-testid="srp-context-error">
        <strong>Context unavailable</strong>
        <p>{resource.error}</p>
        <p className="srp-muted">Prior rows were cleared; retry to reload the dossier.</p>
        <button
          className="btn primary srp-submit"
          onClick={() => setNonce((value) => value + 1)}
          type="button"
        >
          Retry
        </button>
      </div>
    );
  }
  if (context === null) {
    return <p className="srp-muted">No context loaded for this service yet.</p>;
  }
  if (context.error !== null) {
    return (
      <div className="srp-state srp-error" role="alert" data-testid="srp-context-error">
        <strong>
          {context.error.code}: {context.error.message}
        </strong>
        <p>No runtime context is shown because the context route returned an error.</p>
        <button
          className="btn primary srp-submit"
          onClick={() => setNonce((value) => value + 1)}
          type="button"
        >
          Retry
        </button>
      </div>
    );
  }

  const infraRows = context.infrastructure;
  const cloudRows = context.cloudResources;
  const rl = context.resultLimits;
  const infraPageClamped = clampPage(infraPage, infraRows.length, SERVICE_CONTEXT_PAGE_SIZE);
  const cloudPageClamped = clampPage(cloudPage, cloudRows.length, SERVICE_CONTEXT_PAGE_SIZE);
  const infraServerTotal = rl.infrastructureCount;
  const cloudServerTotal = rl.cloudResourceCount;
  const infraRange = formatBoundedRange(
    infraPageClamped,
    SERVICE_CONTEXT_PAGE_SIZE,
    infraRows.length,
    infraServerTotal,
    rl.infrastructureTruncated,
  );
  const cloudRange = formatBoundedRange(
    cloudPageClamped,
    SERVICE_CONTEXT_PAGE_SIZE,
    cloudRows.length,
    cloudServerTotal,
    rl.cloudResourcesTruncated,
  );
  const hasDegradation = context.partialReasons.length > 0 || context.limitations.length > 0;
  const infraDegraded = hasSectionDegradation(context.partialReasons, "infra");
  const cloudDegraded = hasSectionDegradation(context.partialReasons, "cloud");

  return (
    <div className="srp-tab-body" data-testid="srp-context-tab">
      <div className="grid g-4">
        <StatTile
          color="var(--ember)"
          label="Infrastructure"
          sub={
            rl.infrastructureTruncated
              ? `capped at ${infraRows.length} (${infraServerTotal ?? infraRows.length} total)`
              : "provisions & manifests"
          }
          value={
            rl.infrastructureTruncated
              ? `${infraRows.length}+`
              : (infraServerTotal ?? infraRows.length)
          }
        />
        <StatTile
          color="var(--teal)"
          label="Cloud resources"
          sub={
            rl.cloudResourcesTruncated
              ? `capped at ${cloudRows.length} (${cloudServerTotal ?? cloudRows.length} total)`
              : "observed runtime resources"
          }
          value={
            rl.cloudResourcesTruncated
              ? `${cloudRows.length}+`
              : (cloudServerTotal ?? cloudRows.length)
          }
        />
        <StatTile
          color="var(--violet)"
          label="Entry points"
          sub={`${context.hostnames.length} hostname${context.hostnames.length === 1 ? "" : "s"}`}
          value={context.entrypoints.length}
        />
        <StatTile
          color="var(--med)"
          label="Environments"
          sub={context.environments.length > 0 ? context.environments.join(", ") : "none observed"}
          value={context.environments.length}
        />
      </div>

      {hasDegradation ? (
        <div className="srp-notice" data-testid="srp-context-degraded" role="status">
          <strong>Context completeness & limitations</strong>
          {context.partialReasons.map((reason) => (
            <span key={`partial:${reason}`}>
              <Badge tone="warn">partial</Badge> <span className="mono">{reason}</span>
            </span>
          ))}
          {context.limitations.map((lim) => (
            <span key={`limit:${lim}`}>
              <Badge tone="neutral">limitation</Badge> {lim}
            </span>
          ))}
        </div>
      ) : null}

      <Panel
        action={
          <div className="srp-truth" style={{ marginBottom: 0 }}>
            {context.truth === null ? (
              <Badge tone="warn">truth unavailable</Badge>
            ) : (
              <>
                {context.truth.capability ? (
                  <span className="mono">{context.truth.capability}</span>
                ) : null}
                <TruthChip level={uiTruth(context.truth.level)} />
                <FreshDot state={uiFresh(context.truth.freshness.state)} />
              </>
            )}
          </div>
        }
        sub={
          context.environments.length > 0
            ? `Environments: ${context.environments.join(", ")}`
            : `GET /api/v0/services/${trimmed}/context?downstream_read_limit=25&evidence_detail=handles`
        }
        title="Runtime Context & Infrastructure"
      >
        <div className="srp-grid">
          <section
            className="srp-section"
            aria-label="Infrastructure"
            data-testid="srp-infrastructure"
          >
            <h3>Infrastructure</h3>
            {infraRows.length === 0 ? (
              <p className="srp-muted">
                {infraDegraded
                  ? "Infrastructure read was degraded; see limitations above."
                  : "No infrastructure rows returned."}
              </p>
            ) : (
              <>
                <div className="srp-list">
                  {pageSlice(infraRows, infraPageClamped, SERVICE_CONTEXT_PAGE_SIZE).map(
                    (row, index) => (
                      <article key={`${row.kind}:${row.name}:${index}`}>
                        <strong>{row.name || humanLabel(row.kind) || "Infrastructure"}</strong>
                        <p>
                          {[humanLabel(row.kind), row.provider]
                            .filter((part) => part.length > 0)
                            .join(" · ") || "Provisioned resource"}
                        </p>
                        {row.detail.length > 0 ? (
                          <small className="mono">{row.detail}</small>
                        ) : null}
                      </article>
                    ),
                  )}
                </div>
                <Pager
                  range={infraRange}
                  onPrev={() => setInfraPage(infraPageClamped - 1)}
                  onNext={() => setInfraPage(infraPageClamped + 1)}
                  prevDisabled={infraPageClamped <= 1}
                  nextDisabled={infraPageClamped * SERVICE_CONTEXT_PAGE_SIZE >= infraRows.length}
                />
              </>
            )}
          </section>

          <section
            className="srp-section"
            aria-label="Cloud resources"
            data-testid="srp-cloud-resources"
          >
            <h3>Cloud resources</h3>
            {cloudRows.length === 0 ? (
              <p className="srp-muted">
                {cloudDegraded
                  ? "Cloud resource read was degraded; see limitations above."
                  : "No cloud resources returned."}
              </p>
            ) : (
              <>
                <div className="srp-list">
                  {pageSlice(cloudRows, cloudPageClamped, SERVICE_CONTEXT_PAGE_SIZE).map(
                    (row, index) => (
                      <article key={`${row.kind}:${row.name}:${index}`}>
                        <strong>{row.name || "Cloud resource"}</strong>
                        <p>
                          {[humanLabel(row.kind), row.provider, row.environment]
                            .filter((part) => part.length > 0)
                            .join(" · ") || "Observed cloud resource"}
                        </p>
                      </article>
                    ),
                  )}
                </div>
                <Pager
                  range={cloudRange}
                  onPrev={() => setCloudPage(cloudPageClamped - 1)}
                  onNext={() => setCloudPage(cloudPageClamped + 1)}
                  prevDisabled={cloudPageClamped <= 1}
                  nextDisabled={cloudPageClamped * SERVICE_CONTEXT_PAGE_SIZE >= cloudRows.length}
                />
              </>
            )}
          </section>

          <section className="srp-section" aria-label="Entry points">
            <h3>Entry points</h3>
            {context.entrypoints.length === 0 && context.hostnames.length === 0 ? (
              <p className="srp-muted">No entry points or hostnames returned.</p>
            ) : (
              <div className="srp-list">
                {context.entrypoints.map((row, index) => (
                  <article key={`entry:${row.name}:${index}`}>
                    <strong>{row.name || "Entry point"}</strong>
                    {row.detail.length > 0 ? <p>{row.detail}</p> : null}
                  </article>
                ))}
                {context.hostnames.map((row, index) => (
                  <article key={`host:${row.name}:${index}`}>
                    <strong>{row.name || "Hostname"}</strong>
                    {row.detail.length > 0 ? <p>{row.detail}</p> : null}
                  </article>
                ))}
              </div>
            )}
          </section>
        </div>
      </Panel>
    </div>
  );
}

function formatBoundedRange(
  page: number,
  pageSize: number,
  returned: number,
  serverTotal: number | null,
  truncated: boolean,
): string {
  const base = pageRange(page, pageSize, returned);
  if (truncated && serverTotal !== null && serverTotal > returned) {
    return `${base} (capped at ${returned}; ${serverTotal} total)`;
  }
  if (truncated) {
    return `${base} (capped by server limit)`;
  }
  return base;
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
      <button
        className="btn ghost srp-action-btn"
        disabled={prevDisabled}
        onClick={onPrev}
        type="button"
      >
        Previous
      </button>
      <span className="srp-muted">{range}</span>
      <button
        className="btn ghost srp-action-btn"
        disabled={nextDisabled}
        onClick={onNext}
        type="button"
      >
        Next
      </button>
    </div>
  );
}

function hasSectionDegradation(reasons: readonly string[], section: "infra" | "cloud"): boolean {
  return reasons.some((reason) => {
    const lower = reason.toLowerCase();
    if (lower.includes("graph") || lower.includes("context_read")) return true;
    return section === "infra"
      ? lower.includes("infra")
      : lower.includes("cloud") ||
          lower.includes("aws") ||
          lower.includes("gcp") ||
          lower.includes("azure");
  });
}

function humanLabel(value: string): string {
  return value.replace(/_/g, " ").replace(/\b\w/g, (letter) => letter.toUpperCase());
}
