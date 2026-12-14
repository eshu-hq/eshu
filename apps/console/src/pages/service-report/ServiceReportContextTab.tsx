// pages/service-report/ServiceReportContextTab.tsx
// Tab 2 (lazy): Runtime Context & Infrastructure. Zero-useEffect: the context
// dossier loads through useAsyncResource gated on the active flag, so this
// tab issues zero requests while another tab is selected. The loader always
// applies the Go server-side bounds (downstream_read_limit=25,
// evidence_detail=handles); rows beyond the render page paginate client-side.
// Failed refetches clear stale rows (resetDataOnReload) with Retry recovery.

import { useState } from "react";

import { clampPage, pageRange, pageSlice, parsePageParam } from "./serviceReportPaging";
import type { EshuApiClient } from "../../api/client";
import {
  loadServiceReportContext,
  SERVICE_CONTEXT_PAGE_SIZE,
} from "../../api/serviceReportContext";
import { Badge, FreshDot, TruthChip } from "../../components/atoms";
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
  const resource = useAsyncResource(
    async (signal) => {
      if (client === undefined) {
        throw new Error("Connect to an Eshu API to read runtime context.");
      }
      return loadServiceReportContext(client, trimmed, signal);
    },
    [client, trimmed, nonce],
    {
      enabled: active && client !== undefined && trimmed.length > 0,
      fallbackError: "Service runtime context is unavailable.",
      resetDataOnReload: true,
    },
  );
  const context = resource.data !== null && resource.data.serviceName !== "" ? resource.data : null;
  const failed = context !== null && context.error !== null ? context.error : null;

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
  const errorText = failed !== null ? `${failed.code}: ${failed.message}` : resource.error;
  if (errorText !== null && context === null) {
    return (
      <div className="srp-state srp-error" role="alert" data-testid="srp-context-error">
        <strong>Context unavailable</strong>
        <p>{errorText}</p>
        <p className="srp-muted">Prior rows were cleared; retry to reload the dossier.</p>
        <button className="btn" onClick={() => setNonce((value) => value + 1)} type="button">
          Retry
        </button>
      </div>
    );
  }
  if (context === null) {
    return <p className="srp-muted">No context loaded for this service yet.</p>;
  }

  const infraTotal = context.infrastructure.length;
  const cloudTotal = context.cloudResources.length;
  const infraPageClamped = clampPage(
    parsePageParam(String(infraPage)),
    infraTotal,
    SERVICE_CONTEXT_PAGE_SIZE,
  );
  const cloudPageClamped = clampPage(
    parsePageParam(String(cloudPage)),
    cloudTotal,
    SERVICE_CONTEXT_PAGE_SIZE,
  );

  return (
    <div data-testid="srp-context-tab">
      <div className="srp-truth">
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
        {context.environments.length > 0 ? (
          <span className="srp-muted">Environments: {context.environments.join(", ")}</span>
        ) : null}
      </div>

      {Object.keys(context.counts).length > 0 ? (
        <section className="srp-coverage" aria-label="Context counts">
          <div className="srp-chip-row">
            {Object.entries(context.counts).map(([key, value]) => (
              <span key={key}>
                {humanLabel(key)}: {value}
              </span>
            ))}
          </div>
        </section>
      ) : null}

      <div className="srp-grid">
        <section
          className="srp-section"
          aria-label="Infrastructure"
          data-testid="srp-infrastructure"
        >
          <h3>Infrastructure</h3>
          {infraTotal === 0 ? (
            <p className="srp-muted">No infrastructure rows returned.</p>
          ) : (
            <>
              <div className="srp-list">
                {pageSlice(context.infrastructure, infraPageClamped, SERVICE_CONTEXT_PAGE_SIZE).map(
                  (row, index) => (
                    <article key={`${row.kind}:${row.name}:${index}`}>
                      <strong>{row.name || humanLabel(row.kind) || "Infrastructure"}</strong>
                      <p>
                        {[humanLabel(row.kind), row.provider]
                          .filter((part) => part.length > 0)
                          .join(" · ") || "Provisioned resource"}
                      </p>
                      {row.detail.length > 0 ? <small className="mono">{row.detail}</small> : null}
                    </article>
                  ),
                )}
              </div>
              <Pager
                range={pageRange(infraPageClamped, SERVICE_CONTEXT_PAGE_SIZE, infraTotal)}
                onPrev={() => setInfraPage(infraPageClamped - 1)}
                onNext={() => setInfraPage(infraPageClamped + 1)}
                prevDisabled={infraPageClamped <= 1}
                nextDisabled={infraPageClamped * SERVICE_CONTEXT_PAGE_SIZE >= infraTotal}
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
          {cloudTotal === 0 ? (
            <p className="srp-muted">No cloud resources returned.</p>
          ) : (
            <>
              <div className="srp-list">
                {pageSlice(context.cloudResources, cloudPageClamped, SERVICE_CONTEXT_PAGE_SIZE).map(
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
                range={pageRange(cloudPageClamped, SERVICE_CONTEXT_PAGE_SIZE, cloudTotal)}
                onPrev={() => setCloudPage(cloudPageClamped - 1)}
                onNext={() => setCloudPage(cloudPageClamped + 1)}
                prevDisabled={cloudPageClamped <= 1}
                nextDisabled={cloudPageClamped * SERVICE_CONTEXT_PAGE_SIZE >= cloudTotal}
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
      {resource.loading ? <p className="srp-muted">Reloading context…</p> : null}
    </div>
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

function humanLabel(value: string): string {
  return value.replace(/_/g, " ").replace(/\b\w/g, (letter) => letter.toUpperCase());
}
