// pages/codeGraph/CodeGraphDivergenceTab.tsx
// Divergence report, findings, and investigation for /code-graph (#12805).

import { useState } from "react";

import {
  DIVERGENCE_KIND_OPTIONS,
  validateDivergenceFindings,
  validateDivergenceInvestigate,
} from "./codeGraphTabState";
import {
  CheckboxField,
  FilterActions,
  FilterField,
  OffsetPagination,
  WorkbenchError,
} from "./CodeGraphWorkbenchShared";
import type { EshuApiClient } from "../../api/client";
import {
  loadDivergenceFindings,
  loadDivergenceInvestigation,
  loadDivergenceReport,
  type DivergenceFindingsQuery,
  type DivergenceInvestigateQuery,
} from "../../api/codeWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export function CodeGraphDivergenceTab({
  client,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly repoId: string;
}): React.JSX.Element {
  const [kind, setKind] = useState("");
  const [limit, setLimit] = useState(25);
  const [includeTests, setIncludeTests] = useState(false);
  const [submitted, setSubmitted] = useState<DivergenceFindingsQuery | null>(null);
  const [validation, setValidation] = useState("");
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<readonly number[]>([]);
  const [findingsRetryNonce, setFindingsRetryNonce] = useState(0);
  const [reportRetryNonce, setReportRetryNonce] = useState(0);
  const [investigate, setInvestigate] = useState<DivergenceInvestigateQuery | null>(null);
  const [investigateNonce, setInvestigateNonce] = useState(0);
  const submittedKey = submitted ? JSON.stringify(submitted) : "";
  const findings = useAsyncResource(
    async (signal) => {
      if (!client || !submitted) throw new Error("divergence findings unavailable");
      return loadDivergenceFindings(client, { ...submitted, offset }, { signal });
    },
    [client, findingsRetryNonce, offset, submittedKey],
    {
      enabled: client !== undefined && submitted !== null,
      fallbackError: "failed to load divergence findings",
      resetDataOnReload: true,
    },
  );
  const report = useAsyncResource(
    async (signal) => {
      if (!client || !submitted) throw new Error("divergence report unavailable");
      return loadDivergenceReport(
        client,
        {
          includeTests: submitted.includeTests,
          offset: 0,
          repoId: submitted.repoId,
          topPerKind: 3,
        },
        { signal },
      );
    },
    [client, reportRetryNonce, submittedKey],
    {
      enabled: client !== undefined && submitted !== null,
      fallbackError: "failed to load divergence report",
      resetDataOnReload: true,
    },
  );
  const investigation = useAsyncResource(
    async (signal) => {
      if (!client || !investigate) throw new Error("divergence investigation unavailable");
      return loadDivergenceInvestigation(client, investigate, { signal });
    },
    [client, investigate ? JSON.stringify(investigate) : "", investigateNonce],
    {
      enabled: client !== undefined && investigate !== null,
      fallbackError: "failed to investigate divergence finding",
      resetDataOnReload: true,
    },
  );
  const apply = (): void => {
    const message = validateDivergenceFindings({ kind, limit, offset: 0, repoId });
    setValidation(message);
    if (message !== "") return;
    setOffset(0);
    setHistory([]);
    setInvestigate(null);
    setSubmitted({ includeTests, kind, limit, repoId });
  };
  const clear = (): void => {
    setSubmitted(null);
    setInvestigate(null);
    setValidation("");
    setOffset(0);
    setHistory([]);
    setKind("");
  };
  const rows = findings.data?.findings ?? [];
  return (
    <div className="codegraph-tab-body" data-testid="codegraph-divergence">
      <Panel
        sub="Repository-level summary of drift between declared and observed code structure."
        title="Divergence report"
      >
        {report.loading ? <p className="t-mut">Loading divergence report…</p> : null}
        {report.error ? (
          <WorkbenchError
            error={report.error}
            onRetry={() => setReportRetryNonce((n) => n + 1)}
            retryLabel="Retry divergence"
          />
        ) : null}
        {!report.loading && !report.error && report.data ? (
          <div className="codegraph-badge-row">
            <Badge tone="violet">total {report.data.total}</Badge>
            {Object.entries(report.data.counts).map(([name, count]) => (
              <Badge key={name} tone={count > 0 ? "warn" : "neutral"}>
                {name} {count}
              </Badge>
            ))}
          </div>
        ) : null}
        {!submitted ? <p className="empty">Run the findings query to load the report.</p> : null}
      </Panel>
      <Panel
        sub="Individual structural divergence findings across the selected repository."
        title="Divergence findings"
      >
        <div className="codegraph-filter-bar">
          <FilterField label="Kind">
            <select
              aria-label="Divergence kind"
              onChange={(e) => setKind(e.target.value)}
              value={kind}
            >
              {DIVERGENCE_KIND_OPTIONS.map((option) => (
                <option key={option.id || "all"} value={option.id}>
                  {option.label}
                </option>
              ))}
            </select>
          </FilterField>
          <FilterField label="Limit">
            <input
              aria-label="Divergence limit"
              max={100}
              min={1}
              onChange={(e) => setLimit(Number(e.target.value))}
              type="number"
              value={limit}
            />
          </FilterField>
          <CheckboxField checked={includeTests} label="Include tests" onChange={setIncludeTests} />
          <FilterActions applyLabel="Load findings" onApply={apply} onClear={clear} />
        </div>
        {validation ? <WorkbenchError error={validation} /> : null}
        {findings.error ? (
          <WorkbenchError
            error={findings.error}
            onRetry={() => setFindingsRetryNonce((n) => n + 1)}
            retryLabel="Retry findings"
          />
        ) : null}
        {findings.loading ? <p className="t-mut">Loading divergence findings…</p> : null}
        {!findings.loading && !findings.error && findings.data ? (
          rows.length ? (
            <table className="tbl codegraph-table">
              <thead>
                <tr>
                  <th>Finding</th>
                  <th>Kind</th>
                  <th>Score</th>
                  <th>Members</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={row.id || row.fingerprint}>
                    <td>
                      <button
                        className="codegraph-row-btn mono"
                        onClick={() => {
                          if (!submitted) return;
                          const query = {
                            fingerprint: row.fingerprint,
                            includeTests: submitted.includeTests,
                            kind: row.kind.replace("parallel_implementation.", ""),
                            repoId: submitted.repoId,
                          };
                          const message = validateDivergenceInvestigate(query);
                          setValidation(message);
                          if (message === "") setInvestigate(query);
                        }}
                        type="button"
                      >
                        {row.members[0]?.entityName || row.fingerprint || row.id}
                      </button>
                    </td>
                    <td>{row.kind}</td>
                    <td>{row.score}</td>
                    <td>{row.totalMembers}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="empty">No divergence findings returned.</p>
          )
        ) : null}
        {submitted && findings.data ? (
          <OffsetPagination
            canNext={findings.data.page.nextOffset !== null}
            canPrevious={history.length > 0}
            label="Divergence findings"
            loading={findings.loading}
            offset={offset}
            onNext={() => {
              const next = findings.data?.page.nextOffset;
              if (next === null || next === undefined) return;
              setHistory((h) => [...h, offset]);
              setOffset(next);
            }}
            onPrevious={() => {
              const prev = history[history.length - 1];
              if (prev === undefined) return;
              setHistory(history.slice(0, -1));
              setOffset(prev);
            }}
          />
        ) : null}
      </Panel>
      {investigate ? (
        <div data-testid="codegraph-divergence-investigation">
          <Panel
            sub="Supporting code evidence and recommended next checks for the selected finding."
            title="Finding investigation"
          >
            {investigation.loading ? <p className="t-mut">Loading investigation…</p> : null}
            {investigation.error ? (
              <WorkbenchError
                error={investigation.error}
                onRetry={() => setInvestigateNonce((n) => n + 1)}
                retryLabel="Retry investigation"
              />
            ) : null}
            {!investigation.loading && !investigation.error && investigation.data?.finding ? (
              <>
                <p className="mono">{investigation.data.finding.fingerprint}</p>
                <p>
                  {investigation.data.finding.kind} · score {investigation.data.finding.score} ·{" "}
                  {investigation.data.finding.totalMembers} members
                </p>
                {investigation.data.finding.members.map((memberRow) => (
                  <p className="mono" key={memberRow.entityId}>
                    {memberRow.entityName} · {memberRow.filePath}:{memberRow.startLine}
                  </p>
                ))}
                {investigation.data.nextSteps.map((step) => (
                  <p key={`${step.tool}:${step.purpose}`}>
                    {step.tool}: {step.purpose}
                  </p>
                ))}
              </>
            ) : null}
          </Panel>
        </div>
      ) : null}
    </div>
  );
}
