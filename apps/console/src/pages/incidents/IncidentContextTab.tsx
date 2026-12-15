// pages/incidents/IncidentContextTab.tsx
// Tab 2: Zero-useEffect incident context detail backed by
// GET /api/v0/incidents/{incident_id}/context.

import { useMemo, useState } from "react";

import type { EshuApiClient } from "../../api/client";
import { loadIncidentContext } from "../../api/incidentContext";
import { Panel, StatTile } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import {
  AmbiguousEvidence,
  EvidencePath,
  IncidentSummary,
  MissingEvidence,
  RelatedChanges,
  Timeline,
  statRows,
} from "../IncidentContextSections";

export interface IncidentContextQueryInput {
  readonly incidentId: string;
  readonly limit: number;
  readonly provider: string;
  readonly scopeId: string;
  readonly serviceId: string;
  readonly since: string;
  readonly until: string;
}

export interface IncidentContextTabProps {
  readonly client?: EshuApiClient;
  readonly live: boolean;
  readonly query: IncidentContextQueryInput;
  readonly onOpenService?: (name: string) => void;
}

export function IncidentContextTab({
  client,
  live,
  query,
  onOpenService,
}: IncidentContextTabProps): React.JSX.Element {
  const [retryNonce, setRetryNonce] = useState(0);
  const incidentId = query.incidentId.trim();
  const canLoad = live && client !== undefined && incidentId.length > 0;

  const res = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API connection unavailable."));
      return loadIncidentContext(client, query, { signal });
    },
    [
      client,
      incidentId,
      query.provider,
      query.scopeId,
      query.serviceId,
      query.since,
      query.until,
      query.limit,
      retryNonce,
    ],
    {
      enabled: canLoad,
      fallbackError: "Failed to load incident context.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  const result = res.data;
  const context = result?.status === "ready" ? result.context : null;
  const stats = useMemo(() => statRows(context), [context]);

  return (
    <div className="inc-tab-body" data-testid="incidents-context-tab">
      {result?.status === "unavailable" ? (
        <div className="inc-error-bar" role="alert">
          <p className="src-err" style={{ margin: 0 }}>
            {result.error}
          </p>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}
      {res.error ? (
        <div className="inc-error-bar" role="alert">
          <span>
            <strong>Incident context failed:</strong> {res.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      <div className="grid g-4">
        {stats.map((stat) => (
          <StatTile
            color={stat.color}
            key={stat.label}
            label={stat.label}
            sub={stat.sub}
            value={stat.value}
          />
        ))}
      </div>

      <div className="incident-layout">
        <Panel title="Incident">
          {res.loading ? <p className="empty">Loading incident context...</p> : null}
          {!res.loading && context === null ? (
            <p className="empty">No incident context loaded.</p>
          ) : null}
          {context !== null ? (
            <IncidentSummary
              incident={context.incident}
              onOpenService={onOpenService}
              truth={result?.status === "ready" ? result.truth : null}
            />
          ) : null}
        </Panel>
        <Panel
          sub={context?.answerMetadata.coverage.queryShape ?? "incident_context_evidence_path"}
          title="Coverage"
        >
          {context !== null ? (
            <div className="incident-coverage">
              <span>{context.query.provider}</span>
              <span>{context.query.scopeId || "unscoped"}</span>
              <span>limit {context.query.limit}</span>
              <span>{context.truncated ? "truncated" : "complete"}</span>
              {context.answerMetadata.partialReasons.map((reason) => (
                <span key={reason}>{reason.replace(/_/g, " ")}</span>
              ))}
            </div>
          ) : (
            <p className="empty">No coverage metadata loaded.</p>
          )}
        </Panel>
      </div>

      <div className="incident-evidence-grid">
        <Panel title="Evidence path">
          {context !== null ? (
            <EvidencePath rows={context.evidencePath} />
          ) : (
            <p className="empty">No evidence path loaded.</p>
          )}
        </Panel>
        <Panel title="Missing evidence">
          {context !== null ? (
            <MissingEvidence rows={context.missingEvidence} />
          ) : (
            <p className="empty">No missing evidence loaded.</p>
          )}
        </Panel>
        <Panel title="Ambiguity">
          {context !== null ? (
            <AmbiguousEvidence rows={context.ambiguousEvidence} />
          ) : (
            <p className="empty">No ambiguous evidence loaded.</p>
          )}
        </Panel>
      </div>

      <div className="incident-lower-grid">
        <Panel title="Related changes">
          {context !== null ? (
            <RelatedChanges rows={context.relatedChanges} />
          ) : (
            <p className="empty">No related changes loaded.</p>
          )}
        </Panel>
        <Panel title="Timeline">
          {context !== null ? (
            <Timeline rows={context.timeline} />
          ) : (
            <p className="empty">No timeline loaded.</p>
          )}
        </Panel>
      </div>
    </div>
  );
}
