import { useState, type FormEvent } from "react";

import {
  CicdCellStack,
  CicdTruthSummary,
  formatLabel,
  formatTimestamp,
  shortSha,
  statusToneClass,
} from "./cicdFormat";
import { CicdRunInspector } from "./CicdReadModelInspectors";
import {
  parseLimitInput,
  sharedFiltersKey,
  type CicdCorrelationFormState,
  type SharedCicdFilters,
} from "./cicdUrlState";
import { loadCICDRuns, type CICDRunRow, type CICDRunsPage } from "../../api/cicdReadModels";
import type { EshuApiClient } from "../../api/client";
import { Panel } from "../../components/atoms";
import { useKeysetPager } from "../cloud/useKeysetPager";

interface RunsFormState {
  readonly branch: string;
  readonly commitSha: string;
  readonly environment: string;
  readonly limit: string;
  readonly provider: string;
  readonly repositoryId: string;
  readonly scopeId: string;
  readonly status: string;
  readonly workflowName: string;
}

const EMPTY_RUNS_FORM: RunsFormState = {
  branch: "",
  commitSha: "",
  environment: "",
  limit: "25",
  provider: "",
  repositoryId: "",
  scopeId: "",
  status: "",
  workflowName: "",
};

function seededRunsForm(shared: SharedCicdFilters): RunsFormState {
  return {
    ...EMPTY_RUNS_FORM,
    commitSha: shared.commitSha,
    environment: shared.environment,
    provider: shared.provider,
    repositoryId: shared.repositoryId,
    scopeId: shared.scopeId,
  };
}

function runsFormKey(form: RunsFormState): string {
  return JSON.stringify([
    form.scopeId.trim(),
    form.repositoryId.trim(),
    form.workflowName.trim(),
    form.branch.trim(),
    form.commitSha.trim(),
    form.environment.trim(),
    form.status.trim(),
    form.provider.trim(),
    form.limit.trim() || "25",
  ]);
}

export default function CicdRunsPanel({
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
    readonly applied: RunsFormState;
    readonly draft: RunsFormState;
    readonly sharedKey: string;
  }>(() => {
    const initial = seededRunsForm(sharedFilters);
    return { applied: initial, draft: initial, sharedKey };
  });

  if (state.sharedKey !== sharedKey) {
    const next = seededRunsForm(sharedFilters);
    setState({ applied: next, draft: next, sharedKey });
  }

  const current =
    state.sharedKey === sharedKey
      ? state
      : {
          applied: seededRunsForm(sharedFilters),
          draft: seededRunsForm(sharedFilters),
          sharedKey,
        };

  const [nonce, setNonce] = useState(0);
  const [selected, setSelected] = useState<{
    readonly key: string;
    readonly scope: string;
  } | null>(null);

  const pagerScopeKey = `${runsFormKey(current.applied)}|${nonce}`;
  const pager = useKeysetPager<string, CICDRunsPage>({
    cursorKey: (cursor) => cursor ?? "",
    enabled: canLoad && client !== undefined,
    fallbackError: "failed to load CI/CD workflow runs",
    load: (cursor, signal) =>
      loadCICDRuns(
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
          workflowName: current.applied.workflowName,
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
      ? (page.runs.find((row) => runRowKey(row) === activeSelectedKey) ?? null)
      : null;
  const showPager = page !== null || pager.error !== null || pager.pageNumber > 1;

  function setDraft(updater: (draft: RunsFormState) => RunsFormState): void {
    setState((prev) => {
      const base =
        prev.sharedKey === sharedKey
          ? prev
          : {
              applied: seededRunsForm(sharedFilters),
              draft: seededRunsForm(sharedFilters),
              sharedKey,
            };
      return { ...base, draft: updater(base.draft) };
    });
  }

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (runsFormKey(current.draft) === runsFormKey(current.applied)) {
      setNonce((value) => value + 1);
      return;
    }
    setSelected(null);
    setState((prev) => ({ ...prev, applied: current.draft }));
  }

  function reset(): void {
    setSelected(null);
    setState({ applied: EMPTY_RUNS_FORM, draft: EMPTY_RUNS_FORM, sharedKey });
    setNonce((value) => value + 1);
  }

  return (
    <div className="cicd-runs-tab">
      <form className="cicd-query" onSubmit={submit}>
        <RunsFilterInput
          className="cicd-query-wide"
          label="Repository id"
          value={current.draft.repositoryId}
          onChange={(value) => setDraft((d) => ({ ...d, repositoryId: value }))}
        />
        <RunsFilterInput
          label="Workflow name"
          value={current.draft.workflowName}
          onChange={(value) => setDraft((d) => ({ ...d, workflowName: value }))}
        />
        <RunsFilterInput
          label="Branch"
          value={current.draft.branch}
          onChange={(value) => setDraft((d) => ({ ...d, branch: value }))}
        />
        <RunsFilterInput
          label="Commit sha"
          value={current.draft.commitSha}
          onChange={(value) => setDraft((d) => ({ ...d, commitSha: value }))}
        />
        <RunsFilterInput
          label="Environment"
          value={current.draft.environment}
          onChange={(value) => setDraft((d) => ({ ...d, environment: value }))}
        />
        <RunsFilterInput
          label="Status"
          value={current.draft.status}
          onChange={(value) => setDraft((d) => ({ ...d, status: value }))}
        />
        <RunsFilterInput
          label="Provider"
          value={current.draft.provider}
          onChange={(value) => setDraft((d) => ({ ...d, provider: value }))}
        />
        <RunsFilterInput
          label="Scope id"
          value={current.draft.scopeId}
          onChange={(value) => setDraft((d) => ({ ...d, scopeId: value }))}
        />
        <RunsFilterInput
          label="Limit"
          value={current.draft.limit}
          onChange={(value) => setDraft((d) => ({ ...d, limit: value }))}
        />
        <div className="cicd-query-actions">
          <button className="btn-ghost active" disabled={!canLoad || pager.loading} type="submit">
            {pager.loading ? "Loading..." : "Filter runs"}
          </button>
          <button className="btn-ghost" disabled={pager.loading} onClick={reset} type="button">
            Reset
          </button>
        </div>
      </form>

      <div className={`cicd-workbench mt${selectedRow ? " has-inspector" : ""}`}>
        <Panel
          title="Workflow runs"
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
              {page.runs.length === 0 ? (
                <p className="empty">No workflow runs match this filter scope.</p>
              ) : (
                <div className="cicd-table-wrap">
                  <table className="tbl cicd-table cicd-runs-table">
                    <thead>
                      <tr>
                        <th>Workflow &amp; Run</th>
                        <th>Scope</th>
                        <th>Status &amp; Result</th>
                        <th>Started</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {page.runs.map((row) => {
                        const rowKey = runRowKey(row);
                        const isSelected = activeSelectedKey === rowKey;
                        const toggleSelect = () =>
                          setSelected(isSelected ? null : { key: rowKey, scope: selectionScope });
                        const runMeta = [
                          row.runId,
                          row.runNumber ? `#${row.runNumber}` : "",
                          row.runAttempt ? `attempt ${row.runAttempt}` : "",
                        ]
                          .filter(Boolean)
                          .join(" · ");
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
                                  {row.workflowName || row.runId || "workflow run"}
                                </button>
                                <small className="mono">{runMeta || row.provider}</small>
                              </div>
                            </td>
                            <td>
                              <CicdCellStack
                                sub={[row.branch, shortSha(row.commitSha), row.environment]
                                  .filter(Boolean)
                                  .join(" | ")}
                                title={row.repositoryId || "repository unknown"}
                              />
                            </td>
                            <td>
                              <div className="cicd-cell-stack">
                                <div className="cicd-status-pair">
                                  {row.status ? (
                                    <span
                                      className={`cicd-status-badge ${statusToneClass(row.status)}`}
                                    >
                                      {formatLabel(row.status)}
                                    </span>
                                  ) : null}
                                  {row.result ? (
                                    <span
                                      className={`cicd-status-badge ${statusToneClass(row.result)}`}
                                    >
                                      {formatLabel(row.result)}
                                    </span>
                                  ) : null}
                                </div>
                                <small className="mono">
                                  {[row.event, row.actor].filter(Boolean).join(" · ")}
                                </small>
                              </div>
                            </td>
                            <td>
                              <CicdCellStack
                                sub={row.provider}
                                title={formatTimestamp(row.startedAt || row.observedAt)}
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
                                      ...(row.environment ? { environment: row.environment } : {}),
                                      provider: row.provider,
                                      providerRunId: row.runId,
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
              {pager.loading ? "Loading workflow runs..." : "No workflow runs loaded."}
            </p>
          ) : null}
          {showPager ? (
            <nav aria-label="Workflow runs pages" className="cicd-pager">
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
          <CicdRunInspector
            onClose={() => setSelected(null)}
            onPivotCorrelate={onPivotCorrelate}
            row={selectedRow}
          />
        ) : null}
      </div>
    </div>
  );
}

function RunsFilterInput({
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

function runRowKey(row: CICDRunRow): string {
  return `${row.scopeId}|${row.provider}|${row.runId}|${row.runAttempt}`;
}
