import { useState, type FormEvent } from "react";

import {
  CicdCellStack,
  CicdTruthSummary,
  formatLabel,
  formatTimestamp,
  shortSha,
  statusToneClass,
} from "./cicdFormat";
import { CicdDeploymentInspector } from "./CicdReadModelInspectors";
import {
  parseLimitInput,
  sharedFiltersKey,
  type CicdCorrelationFormState,
  type SharedCicdFilters,
} from "./cicdUrlState";
import {
  loadCICDDeployments,
  type CICDDeploymentRow,
  type CICDDeploymentsPage,
} from "../../api/cicdReadModels";
import type { EshuApiClient } from "../../api/client";
import { Panel } from "../../components/atoms";
import { useKeysetPager } from "../cloud/useKeysetPager";

interface DeploymentsFormState {
  readonly branch: string;
  readonly commitSha: string;
  readonly environment: string;
  readonly limit: string;
  readonly provider: string;
  readonly repositoryId: string;
  readonly scopeId: string;
  readonly status: string;
}

const EMPTY_DEPLOYMENTS_FORM: DeploymentsFormState = {
  branch: "",
  commitSha: "",
  environment: "",
  limit: "25",
  provider: "",
  repositoryId: "",
  scopeId: "",
  status: "",
};

function seededDeploymentsForm(shared: SharedCicdFilters): DeploymentsFormState {
  return {
    ...EMPTY_DEPLOYMENTS_FORM,
    commitSha: shared.commitSha,
    environment: shared.environment,
    provider: shared.provider,
    repositoryId: shared.repositoryId,
    scopeId: shared.scopeId,
  };
}

function deploymentsFormKey(form: DeploymentsFormState): string {
  return JSON.stringify([
    form.scopeId.trim(),
    form.repositoryId.trim(),
    form.environment.trim(),
    form.commitSha.trim(),
    form.branch.trim(),
    form.status.trim(),
    form.provider.trim(),
    form.limit.trim() || "25",
  ]);
}

export default function CicdDeploymentsPanel({
  canLoad,
  client,
  onPivotCorrelate,
  sharedFilters,
}: {
  readonly canLoad: boolean;
  readonly client?: EshuApiClient;
  readonly onPivotCorrelate: (target: Partial<CicdCorrelationFormState>) => void;
  readonly sharedFilters: SharedCicdFilters;
}): React.JSX.Element {
  const sharedKey = sharedFiltersKey(sharedFilters);
  const [state, setState] = useState<{
    readonly applied: DeploymentsFormState;
    readonly draft: DeploymentsFormState;
    readonly sharedKey: string;
  }>(() => {
    const initial = seededDeploymentsForm(sharedFilters);
    return { applied: initial, draft: initial, sharedKey };
  });

  if (state.sharedKey !== sharedKey) {
    const next = seededDeploymentsForm(sharedFilters);
    setState({ applied: next, draft: next, sharedKey });
  }

  const current =
    state.sharedKey === sharedKey
      ? state
      : {
          applied: seededDeploymentsForm(sharedFilters),
          draft: seededDeploymentsForm(sharedFilters),
          sharedKey,
        };

  const [nonce, setNonce] = useState(0);
  const [selected, setSelected] = useState<{
    readonly key: string;
    readonly scope: string;
  } | null>(null);

  const pagerScopeKey = `${deploymentsFormKey(current.applied)}|${nonce}`;
  const pager = useKeysetPager<string, CICDDeploymentsPage>({
    cursorKey: (cursor) => cursor ?? "",
    enabled: canLoad && client !== undefined,
    fallbackError: "failed to load CI/CD deployments",
    load: (cursor, signal) =>
      loadCICDDeployments(
        client!,
        {
          branch: current.applied.branch,
          commitSha: current.applied.commitSha,
          cursor: cursor ?? undefined,
          environment: current.applied.environment,
          limit: parseLimitInput(current.applied.limit, 25),
          provider: current.applied.provider,
          repositoryId: current.applied.repositoryId,
          scopeId: current.applied.scopeId,
          status: current.applied.status,
        },
        { signal },
      ),
    nextCursor: (page) => page.nextCursor,
    scopeKey: pagerScopeKey,
  });

  const selectionScope = `${pagerScopeKey}|${pager.pageNumber}`;
  if (selected !== null && selected.scope !== selectionScope) {
    setSelected(null);
  }
  const activeSelectedKey =
    selected !== null && selected.scope === selectionScope ? selected.key : null;

  const page = pager.page;
  const selectedRow =
    page !== null && activeSelectedKey !== null
      ? (page.deployments.find((row) => deploymentRowKey(row) === activeSelectedKey) ?? null)
      : null;
  const showPager = page !== null || pager.error !== null || pager.pageNumber > 1;

  function setDraft(updater: (draft: DeploymentsFormState) => DeploymentsFormState): void {
    setState((prev) => {
      const base =
        prev.sharedKey === sharedKey
          ? prev
          : {
              applied: seededDeploymentsForm(sharedFilters),
              draft: seededDeploymentsForm(sharedFilters),
              sharedKey,
            };
      return { ...base, draft: updater(base.draft) };
    });
  }

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (deploymentsFormKey(current.draft) === deploymentsFormKey(current.applied)) {
      setNonce((value) => value + 1);
      return;
    }
    setSelected(null);
    setState((prev) => ({ ...prev, applied: current.draft }));
  }

  function reset(): void {
    setSelected(null);
    setState({ applied: EMPTY_DEPLOYMENTS_FORM, draft: EMPTY_DEPLOYMENTS_FORM, sharedKey });
    setNonce((value) => value + 1);
  }

  return (
    <div className="cicd-deployments-tab">
      <form className="cicd-query" onSubmit={submit}>
        <DeploymentsFilterInput
          className="cicd-query-wide"
          label="Repository id"
          value={current.draft.repositoryId}
          onChange={(value) => setDraft((d) => ({ ...d, repositoryId: value }))}
        />
        <DeploymentsFilterInput
          label="Environment"
          value={current.draft.environment}
          onChange={(value) => setDraft((d) => ({ ...d, environment: value }))}
        />
        <DeploymentsFilterInput
          label="Branch"
          value={current.draft.branch}
          onChange={(value) => setDraft((d) => ({ ...d, branch: value }))}
        />
        <DeploymentsFilterInput
          label="Commit sha"
          value={current.draft.commitSha}
          onChange={(value) => setDraft((d) => ({ ...d, commitSha: value }))}
        />
        <DeploymentsFilterInput
          label="Status"
          value={current.draft.status}
          onChange={(value) => setDraft((d) => ({ ...d, status: value }))}
        />
        <DeploymentsFilterInput
          label="Provider"
          value={current.draft.provider}
          onChange={(value) => setDraft((d) => ({ ...d, provider: value }))}
        />
        <DeploymentsFilterInput
          label="Scope id"
          value={current.draft.scopeId}
          onChange={(value) => setDraft((d) => ({ ...d, scopeId: value }))}
        />
        <DeploymentsFilterInput
          label="Limit"
          value={current.draft.limit}
          onChange={(value) => setDraft((d) => ({ ...d, limit: value }))}
        />
        <div className="cicd-query-actions">
          <button className="btn-ghost active" disabled={!canLoad || pager.loading} type="submit">
            {pager.loading ? "Loading..." : "Filter deployments"}
          </button>
          <button className="btn-ghost" disabled={pager.loading} onClick={reset} type="button">
            Reset
          </button>
        </div>
      </form>

      <div className={`cicd-workbench mt${selectedRow ? " has-inspector" : ""}`}>
        <Panel
          title="Deployments"
          sub={
            page
              ? `page ${pager.pageNumber} | ${page.count} rows | limit ${page.limit}${page.truncated ? " | more available" : ""}`
              : "current-state read model"
          }
        >
          {page ? <CicdTruthSummary truth={page.truth} /> : null}
          {pager.error ? (
            <p className="src-err" role="alert">
              {pager.error}
            </p>
          ) : null}
          {page ? (
            <>
              {page.deployments.length === 0 ? (
                <p className="empty">No deployments match this filter scope.</p>
              ) : (
                <div className="cicd-table-wrap">
                  <table className="tbl cicd-table cicd-deployments-table">
                    <thead>
                      <tr>
                        <th>Deployment</th>
                        <th>Scope</th>
                        <th>Status</th>
                        <th>Created</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {page.deployments.map((row) => {
                        const rowKey = deploymentRowKey(row);
                        const isSelected = activeSelectedKey === rowKey;
                        const toggleSelect = () =>
                          setSelected(isSelected ? null : { key: rowKey, scope: selectionScope });
                        return (
                          <tr
                            className={isSelected ? "cicd-row selected" : "cicd-row"}
                            key={rowKey}
                          >
                            <td>
                              <div className="cicd-cell-stack">
                                <button
                                  aria-pressed={isSelected}
                                  className="cicd-row-open"
                                  onClick={toggleSelect}
                                  type="button"
                                >
                                  {row.deploymentId || "deployment"}
                                </button>
                                <small className="mono">
                                  {[row.provider, row.task].filter(Boolean).join(" | ")}
                                </small>
                              </div>
                            </td>
                            <td>
                              <div className="cicd-cell-stack">
                                <span className="t-name">
                                  {row.repositoryId || "repository unknown"}
                                </span>
                                <div className="cicd-scope-sub">
                                  {row.environment ? (
                                    <small className="mono">{row.environment}</small>
                                  ) : null}
                                  {row.productionEnvironment === true ? (
                                    <span className="cicd-env-badge cicd-prod-badge">
                                      production
                                    </span>
                                  ) : null}
                                  {row.transientEnvironment === true ? (
                                    <span className="cicd-env-badge cicd-env-declared">
                                      transient
                                    </span>
                                  ) : null}
                                  {row.branch ? <small className="mono">{row.branch}</small> : null}
                                  {row.commitSha ? (
                                    <small className="mono">{shortSha(row.commitSha)}</small>
                                  ) : null}
                                </div>
                              </div>
                            </td>
                            <td>
                              <div className="cicd-cell-stack">
                                <span
                                  className={`cicd-status-badge ${statusToneClass(row.status)}`}
                                >
                                  {formatLabel(row.status || "unknown")}
                                </span>
                                {row.statusId ? (
                                  <small className="mono">{row.statusId}</small>
                                ) : null}
                              </div>
                            </td>
                            <td>
                              <CicdCellStack
                                sub={row.originalEnvironment}
                                title={formatTimestamp(row.providerCreatedAt || row.observedAt)}
                              />
                            </td>
                            <td>
                              <div className="cicd-links">
                                <button className="btn-ghost" onClick={toggleSelect} type="button">
                                  {isSelected ? "Hide" : "Inspect"}
                                </button>
                                <button
                                  className="btn-ghost active"
                                  onClick={() =>
                                    onPivotCorrelate({
                                      commitSha: row.commitSha,
                                      environment: row.environment,
                                      repositoryId: row.repositoryId,
                                    })
                                  }
                                  type="button"
                                >
                                  Correlate
                                </button>
                              </div>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </>
          ) : !pager.error ? (
            <p className="empty">
              {pager.loading ? "Loading deployments..." : "No deployments loaded."}
            </p>
          ) : null}
          {showPager ? (
            <nav aria-label="Deployments pages" className="cicd-pager">
              <span className="t-mut">
                {page
                  ? `Page ${pager.pageNumber} · ${page.count} rows${page.truncated ? " · more available" : ""}`
                  : `Page ${pager.pageNumber}`}
              </span>
              <div className="cicd-pager-buttons">
                <button
                  className="btn-ghost"
                  disabled={!pager.canPrev}
                  onClick={pager.prev}
                  type="button"
                >
                  Previous
                </button>
                {pager.error ? (
                  <button
                    className="btn-ghost"
                    disabled={pager.loading}
                    onClick={pager.retry}
                    type="button"
                  >
                    Retry page
                  </button>
                ) : null}
                <button
                  className={pager.canNext ? "btn-ghost active" : "btn-ghost"}
                  disabled={!pager.canNext}
                  onClick={pager.next}
                  type="button"
                >
                  Next
                </button>
              </div>
            </nav>
          ) : null}
        </Panel>

        {selectedRow ? (
          <CicdDeploymentInspector
            onClose={() => setSelected(null)}
            onPivotCorrelate={onPivotCorrelate}
            row={selectedRow}
          />
        ) : null}
      </div>
    </div>
  );
}

function DeploymentsFilterInput({
  className,
  label,
  onChange,
  value,
}: {
  readonly className?: string;
  readonly label: string;
  readonly onChange: (value: string) => void;
  readonly value: string;
}): React.JSX.Element {
  return (
    <label className={className}>
      <span>{label}</span>
      <input
        aria-label={label}
        className="popover-input mono"
        onChange={(event) => onChange(event.target.value)}
        placeholder="optional"
        value={value}
      />
    </label>
  );
}

function deploymentRowKey(row: CICDDeploymentRow): string {
  return `${row.scopeId}|${row.provider}|${row.deploymentId}`;
}
