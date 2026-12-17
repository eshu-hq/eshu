// pages/findings/FindingsSecretScanningTab.tsx
// Lazy-loaded Tab 4 (Secret Scanning) over GET /api/v0/supply-chain/secret-scanning/alerts
// (security_scanning_alerts_current, metadata_only: true, #12791). Zero useEffect,
// AbortSignal-aware, 7 server filters, risk-signal badges, cursor pagination, and
// cursor-preserving Retry.

import { useState, type FormEvent } from "react";

import {
  FindingsSecretScanningFilters,
  type SecretScanDraft,
} from "./FindingsSecretScanningFilters";
import { FindingsSecretScanningInspector } from "./FindingsSecretScanningInspector";
import {
  alertStateTone,
  clampFindingsLimit,
  formatIsoDate,
  validityTone,
  type FindingsQueryState,
} from "./findingsTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadSecretScanningAlertsPage,
  type FindingsSectionPage,
  type SecretScanningAlertItem,
  type SecretScanningAlertsPageData,
} from "../../api/findingsWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import "../../components/studio/studioPrimitives.css";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

interface FindingsSecretScanningTabProps {
  readonly client: EshuApiClient | undefined;
  readonly inRouter: boolean;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly query: FindingsQueryState;
  readonly repositoryCatalog?: RepositoryCatalogState;
}

function draftFromQuery(query: FindingsQueryState, syncedKey: string): SecretScanDraft {
  return {
    syncedKey,
    repositoryId: query.repositoryId,
    state: query.state,
    secretType: query.secretType,
    validity: query.validity,
    resolution: query.resolution,
    provider: query.provider,
    scopeId: query.scopeId,
    limit: query.limit,
  };
}

export default function FindingsSecretScanningTab({
  client,
  inRouter,
  onPatchQuery,
  query,
  repositoryCatalog,
}: FindingsSecretScanningTabProps): React.JSX.Element {
  const scopeKey = [
    query.repositoryId,
    query.state,
    query.secretType,
    query.validity,
    query.resolution,
    query.provider,
    query.scopeId,
    query.limit,
  ].join("|");

  const [draft, setDraft] = useState<SecretScanDraft>(() => draftFromQuery(query, scopeKey));
  if (draft.syncedKey !== scopeKey) setDraft(draftFromQuery(query, scopeKey));

  const [cursorState, setCursorState] = useState<{
    readonly cursor: string | null;
    readonly nonce: number;
    readonly pageNum: number;
    readonly scope: string;
  }>({ scope: scopeKey, cursor: null, pageNum: 1, nonce: 0 });
  if (cursorState.scope !== scopeKey) {
    setCursorState({ scope: scopeKey, cursor: null, pageNum: 1, nonce: 0 });
  }
  const activeCursor = cursorState.scope === scopeKey ? cursorState.cursor : null;
  const pageNum = cursorState.scope === scopeKey ? cursorState.pageNum : 1;

  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const canLoad = client !== undefined;
  const limit = clampFindingsLimit(query.limit, 50, 200);

  const resource = useAsyncResource<FindingsSectionPage<SecretScanningAlertsPageData>>(
    (signal) =>
      loadSecretScanningAlertsPage(
        client!,
        {
          repositoryId: query.repositoryId || undefined,
          state: query.state || undefined,
          secretType: query.secretType || undefined,
          validity: query.validity || undefined,
          resolution: query.resolution || undefined,
          provider: query.provider || undefined,
          scopeId: query.scopeId || undefined,
          limit,
          cursor: activeCursor ?? undefined,
        },
        { signal },
      ),
    [client, scopeKey, activeCursor, cursorState.nonce],
    {
      enabled: canLoad,
      initialLoading: canLoad,
      resetDataOnReload: true,
      fallbackError: "failed to load secret scanning alerts",
    },
  );

  const alerts = resource.data?.data.alerts ?? [];
  const truncated = resource.data?.data.truncated === true;
  const nextCursor = resource.data?.data.nextCursor ?? null;
  const rowKey = (a: SecretScanningAlertItem) =>
    `${a.scopeId}|${a.provider}|${a.repositoryId}|${a.alertKey}`;
  const inspected = alerts.find((a) => rowKey(a) === selectedKey) ?? null;

  function onSubmit(event: FormEvent, repoIdOverride?: string): void {
    event.preventDefault();
    setSelectedKey(null);
    const repoId = repoIdOverride !== undefined ? repoIdOverride : draft.repositoryId;
    onPatchQuery({
      repository_id: repoId || null,
      state: draft.state || null,
      secret_type: draft.secretType || null,
      validity: draft.validity || null,
      resolution: draft.resolution || null,
      provider: draft.provider || null,
      scope_id: draft.scopeId || null,
      limit: draft.limit || "50",
    });
  }

  function onReset(): void {
    setSelectedKey(null);
    onPatchQuery({
      repository_id: null,
      state: null,
      secret_type: null,
      validity: null,
      resolution: null,
      provider: null,
      scope_id: null,
      limit: "50",
    });
  }

  if (!canLoad) {
    return (
      <div className="findings-tab-body" data-testid="findings-secret-scanning-tab">
        <Panel title="Secret Scanning Alerts">
          <p className="t-mut">
            Connect to a live or demo Eshu API client to query secret scanning alerts.
          </p>
        </Panel>
      </div>
    );
  }

  return (
    <div className="findings-tab-body" data-testid="findings-secret-scanning-tab">
      <div className="findings-metadata-banner" role="note">
        <strong>Metadata-only secret scanning</strong>
        <span>
          Eshu stores alert metadata only (<span className="mono">metadata_only: true</span>). Raw
          secret values, match snippets, and dismissal comments are never ingested or rendered.
        </span>
      </div>

      <FindingsSecretScanningFilters
        draft={draft}
        onChange={setDraft}
        onReset={onReset}
        onSubmit={onSubmit}
        repositoryCatalog={repositoryCatalog}
      />

      <Panel
        action={
          resource.data?.truth ? <TruthChip level={uiTruth(resource.data.truth.level)} /> : null
        }
        className="flush"
        sub="Metadata-only secret scanning alerts"
        title={`${alerts.length} secret scanning alerts (page ${pageNum})`}
      >
        {resource.error !== null ? (
          <div className="findings-error-pad">
            <div className="findings-error-bar" role="alert">
              <span>{resource.error}</span>
              <button
                className="btn-ghost"
                onClick={() =>
                  setCursorState({
                    scope: scopeKey,
                    cursor: activeCursor,
                    pageNum,
                    nonce: cursorState.nonce + 1,
                  })
                }
                type="button"
              >
                Retry
              </button>
            </div>
          </div>
        ) : null}

        {resource.loading && alerts.length === 0 && resource.error === null ? (
          <div className="conn-state compact" role="status">
            <div aria-hidden className="conn-spinner" />
            <p>Loading secret scanning alerts…</p>
          </div>
        ) : (
          <div className="table-scroll">
            <table className="tbl wide findings-table">
              <thead>
                <tr>
                  <th>Secret type &amp; Location</th>
                  <th>State</th>
                  <th>Validity</th>
                  <th>Risk signals</th>
                  <th>Repository</th>
                  <th>Updated</th>
                  <th>Action</th>
                </tr>
              </thead>
              <tbody>
                {alerts.map((alert) => {
                  const key = rowKey(alert);
                  return (
                    <tr className={selectedKey === key ? "is-sel" : undefined} key={key}>
                      <td className="t-name">
                        <div className="cell-stack">
                          <span>{alert.secretTypeDisplayName || alert.secretType}</span>
                          <span className="t-mut mono findings-subcell">{alert.secretType}</span>
                          {alert.filePath ? (
                            <span className="t-mut mono findings-subcell">
                              {alert.filePath}
                              {alert.startLine !== null ? `:${alert.startLine}` : ""}
                            </span>
                          ) : alert.locationType ? (
                            <span className="t-mut mono findings-subcell">
                              {alert.locationType}
                            </span>
                          ) : null}
                        </div>
                      </td>
                      <td>
                        <div className="cell-stack">
                          <Badge tone={alertStateTone(alert.state)}>
                            {alert.state || "unknown"}
                          </Badge>
                          {alert.resolution ? (
                            <span className="t-mut findings-subcell">{alert.resolution}</span>
                          ) : null}
                        </div>
                      </td>
                      <td>
                        <Badge tone={validityTone(alert.validity)}>
                          {alert.validity || "unknown"}
                        </Badge>
                      </td>
                      <td>
                        <div className="row findings-badge-row">
                          {alert.publiclyLeaked === true ? (
                            <Badge tone="crit">Publicly leaked</Badge>
                          ) : null}
                          {alert.pushProtectionBypassed === true ? (
                            <Badge tone="warn">Push protection bypassed</Badge>
                          ) : null}
                          {alert.multiRepo === true ? <Badge tone="warn">Multi-repo</Badge> : null}
                          {alert.publiclyLeaked !== true &&
                          alert.pushProtectionBypassed !== true &&
                          alert.multiRepo !== true ? (
                            <span className="t-mut">—</span>
                          ) : null}
                        </div>
                      </td>
                      <td className="mono findings-subcell">
                        {alert.repositoryName || alert.repositoryId}
                      </td>
                      <td className="mono findings-subcell">
                        {formatIsoDate(alert.providerUpdatedAt)}
                      </td>
                      <td>
                        <button
                          className="btn-ghost findings-inspect-btn"
                          onClick={() => setSelectedKey(key)}
                          type="button"
                        >
                          Inspect
                        </button>
                      </td>
                    </tr>
                  );
                })}
                {alerts.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={7}>
                      No secret scanning alerts matched the active filters.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        )}

        {truncated || pageNum > 1 ? (
          <div className="pager-row">
            <span className="t-mut findings-subcell">
              Page {pageNum}
              {truncated ? " · more secret scanning alerts available" : ""}
            </span>
            <button
              className="btn-ghost"
              disabled={pageNum <= 1 || resource.loading}
              onClick={() =>
                setCursorState({
                  scope: scopeKey,
                  cursor: null,
                  pageNum: 1,
                  nonce: cursorState.nonce,
                })
              }
              type="button"
            >
              First page
            </button>
            <button
              className="btn-ghost"
              disabled={!truncated || nextCursor === null || resource.loading}
              onClick={() => {
                if (nextCursor !== null) {
                  setCursorState({
                    scope: scopeKey,
                    cursor: nextCursor,
                    pageNum: pageNum + 1,
                    nonce: cursorState.nonce,
                  });
                }
              }}
              type="button"
            >
              Next page
            </button>
          </div>
        ) : null}
      </Panel>

      {inspected ? (
        <FindingsSecretScanningInspector
          alert={inspected}
          inRouter={inRouter}
          onClose={() => setSelectedKey(null)}
        />
      ) : null}
    </div>
  );
}
