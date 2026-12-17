// pages/findings/FindingsCodeScanningTab.tsx
// Lazy-loaded Tab 3 (Code Scanning) over GET /api/v0/supply-chain/code-scanning/alerts
// (security_scanning_alerts_current, #12791). Zero useEffect, AbortSignal-aware,
// 6 server-side filters, opaque filter-bound cursor pagination, and cursor-preserving Retry.

import { useMemo, useState, type FormEvent } from "react";

import { FindingsCodeScanningInspector } from "./FindingsCodeScanningInspector";
import {
  alertStateTone,
  clampFindingsLimit,
  formatIsoDate,
  severityTone,
  type FindingsQueryState,
} from "./findingsTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadCodeScanningAlertsPage,
  type CodeScanningAlertItem,
  type CodeScanningAlertsPageData,
  type FindingsSectionPage,
} from "../../api/findingsWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import {
  buildRepoPickerOptions,
  resolveExactEntityValue,
  StudioEntityPicker,
} from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

interface FindingsCodeScanningTabProps {
  readonly client: EshuApiClient | undefined;
  readonly inRouter: boolean;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly query: FindingsQueryState;
  readonly repositoryCatalog?: RepositoryCatalogState;
}

interface CodeScanDraft {
  readonly limit: string;
  readonly provider: string;
  readonly repositoryId: string;
  readonly ruleId: string;
  readonly scopeId: string;
  readonly severity: string;
  readonly state: string;
  readonly syncedKey: string;
}

function draftFromQuery(query: FindingsQueryState, syncedKey: string): CodeScanDraft {
  return {
    syncedKey,
    repositoryId: query.repositoryId,
    state: query.state,
    severity: query.severity,
    ruleId: query.ruleId,
    provider: query.provider,
    scopeId: query.scopeId,
    limit: query.limit,
  };
}

export default function FindingsCodeScanningTab({
  client,
  inRouter,
  onPatchQuery,
  query,
  repositoryCatalog,
}: FindingsCodeScanningTabProps): React.JSX.Element {
  const scopeKey = [
    query.repositoryId,
    query.state,
    query.severity,
    query.ruleId,
    query.provider,
    query.scopeId,
    query.limit,
  ].join("|");

  const [draft, setDraft] = useState<CodeScanDraft>(() => draftFromQuery(query, scopeKey));
  const [repoQuery, setRepoQuery] = useState("");
  if (draft.syncedKey !== scopeKey) {
    setDraft(draftFromQuery(query, scopeKey));
    setRepoQuery("");
  }
  const repoOptions = useMemo(
    () => buildRepoPickerOptions(repositoryCatalog?.repositories ?? []),
    [repositoryCatalog?.repositories],
  );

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

  const resource = useAsyncResource<FindingsSectionPage<CodeScanningAlertsPageData>>(
    (signal) =>
      loadCodeScanningAlertsPage(
        client!,
        {
          repositoryId: query.repositoryId || undefined,
          state: query.state || undefined,
          severity: query.severity || undefined,
          ruleId: query.ruleId || undefined,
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
      fallbackError: "failed to load code scanning alerts",
    },
  );

  const alerts = resource.data?.data.alerts ?? [];
  const truncated = resource.data?.data.truncated === true;
  const nextCursor = resource.data?.data.nextCursor ?? null;
  const rowKey = (a: CodeScanningAlertItem) =>
    `${a.scopeId}|${a.provider}|${a.repositoryId}|${a.alertKey}`;
  const inspected = alerts.find((a) => rowKey(a) === selectedKey) ?? null;

  function onSubmit(event: FormEvent): void {
    event.preventDefault();
    setSelectedKey(null);
    const trimmed = repoQuery.trim();
    const resolvedRepoId = trimmed
      ? resolveExactEntityValue(trimmed, repoOptions)
      : draft.repositoryId;
    if (trimmed) {
      setDraft((prev) => ({ ...prev, repositoryId: resolvedRepoId }));
      setRepoQuery("");
    }
    onPatchQuery({
      repository_id: resolvedRepoId || null,
      state: draft.state || null,
      severity: draft.severity || null,
      rule_id: draft.ruleId || null,
      provider: draft.provider || null,
      scope_id: draft.scopeId || null,
      limit: draft.limit || "50",
    });
  }

  function onReset(): void {
    setSelectedKey(null);
    setRepoQuery("");
    onPatchQuery({
      repository_id: null,
      state: null,
      severity: null,
      rule_id: null,
      provider: null,
      scope_id: null,
      limit: "50",
    });
  }

  if (!canLoad) {
    return (
      <div className="findings-tab-body" data-testid="findings-code-scanning-tab">
        <Panel title="Code Scanning Alerts">
          <p className="t-mut">
            Connect to a live or demo Eshu API client to query code scanning alerts.
          </p>
        </Panel>
      </div>
    );
  }

  return (
    <div className="findings-tab-body" data-testid="findings-code-scanning-tab">
      <form className="findings-filter-bar" onSubmit={onSubmit}>
        <div className="findings-picker-span">
          <StudioEntityPicker
            allowCustom
            emptyMessage="Type a repository name or canonical ID."
            id="findings-code-repo-picker"
            key={scopeKey}
            label="Repository"
            onChange={(repositoryId) => {
              setDraft((prev) => ({ ...prev, repositoryId }));
              setRepoQuery("");
            }}
            onQueryChange={setRepoQuery}
            options={repoOptions}
            placeholder="Search repository by name…"
            value={draft.repositoryId}
          />
        </div>
        <label>
          <span>State</span>
          <select
            aria-label="Code scanning state"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, state: e.target.value })}
            value={draft.state}
          >
            <option value="">All states</option>
            <option value="open">open</option>
            <option value="dismissed">dismissed</option>
            <option value="fixed">fixed</option>
          </select>
        </label>
        <label>
          <span>Severity</span>
          <select
            aria-label="Code scanning severity"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, severity: e.target.value })}
            value={draft.severity}
          >
            <option value="">All severities</option>
            <option value="critical">critical</option>
            <option value="high">high</option>
            <option value="medium">medium</option>
            <option value="low">low</option>
            <option value="error">error</option>
            <option value="warning">warning</option>
            <option value="note">note</option>
          </select>
        </label>
        <label>
          <span>Rule ID</span>
          <input
            aria-label="Code scanning rule ID"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, ruleId: e.target.value })}
            placeholder="js/sql-injection"
            type="text"
            value={draft.ruleId}
          />
        </label>
        <label>
          <span>Provider</span>
          <input
            aria-label="Code scanning provider"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, provider: e.target.value })}
            placeholder="github"
            type="text"
            value={draft.provider}
          />
        </label>
        <label>
          <span>Scope ID</span>
          <input
            aria-label="Code scanning scope ID"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, scopeId: e.target.value })}
            placeholder="scope:..."
            type="text"
            value={draft.scopeId}
          />
        </label>
        <label>
          <span>Page size</span>
          <select
            aria-label="Code scanning page size"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, limit: e.target.value })}
            value={draft.limit}
          >
            <option value="25">25</option>
            <option value="50">50</option>
            <option value="100">100</option>
          </select>
        </label>
        <div className="findings-filter-actions">
          <button className="btn-ghost active" type="submit">
            Apply
          </button>
          <button className="btn-ghost" onClick={onReset} type="button">
            Reset
          </button>
        </div>
      </form>

      <Panel
        action={
          resource.data?.truth ? <TruthChip level={uiTruth(resource.data.truth.level)} /> : null
        }
        className="flush"
        sub="Source-backed code scanning alerts"
        title={`${alerts.length} code scanning alerts (page ${pageNum})`}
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
            <p>Loading code scanning alerts…</p>
          </div>
        ) : (
          <div className="table-scroll">
            <table className="tbl wide findings-table">
              <thead>
                <tr>
                  <th>Rule &amp; Location</th>
                  <th>Severity</th>
                  <th>State</th>
                  <th>Repository</th>
                  <th>Tool &amp; CWEs</th>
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
                          <span className="mono">{alert.ruleId || alert.alertKey}</span>
                          <span className="t-mut findings-subcell">{alert.ruleName || "—"}</span>
                          {alert.filePath ? (
                            <span className="t-mut mono findings-subcell">
                              {alert.filePath}
                              {alert.startLine !== null ? `:${alert.startLine}` : ""}
                            </span>
                          ) : null}
                        </div>
                      </td>
                      <td>
                        <Badge tone={severityTone(alert.severity)}>
                          {alert.severity || "unknown"}
                        </Badge>
                      </td>
                      <td>
                        <Badge tone={alertStateTone(alert.state)}>{alert.state || "unknown"}</Badge>
                      </td>
                      <td className="mono findings-subcell">
                        {alert.repositoryName || alert.repositoryId}
                      </td>
                      <td>
                        <div className="cell-stack">
                          <span className="findings-subcell">{alert.toolName || "—"}</span>
                          <div className="row findings-badge-row">
                            {alert.cwes.map((cwe) => (
                              <Badge key={cwe} tone="teal">
                                {cwe}
                              </Badge>
                            ))}
                          </div>
                        </div>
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
                      No code scanning alerts matched the active filters.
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
              {truncated ? " · more code scanning alerts available" : ""}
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
        <FindingsCodeScanningInspector
          alert={inspected}
          inRouter={inRouter}
          onClose={() => setSelectedKey(null)}
        />
      ) : null}
    </div>
  );
}
