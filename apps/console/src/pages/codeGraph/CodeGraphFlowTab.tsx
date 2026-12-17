// pages/codeGraph/CodeGraphFlowTab.tsx
// CFG/PDG/reaching-def/taint-path evidence for /code-graph (#12805).

import { useState } from "react";

import { FLOW_KIND_OPTIONS, validateCodeFlow } from "./codeGraphTabState";
import {
  FilterActions,
  FilterField,
  OffsetPagination,
  WorkbenchError,
} from "./CodeGraphWorkbenchShared";
import type { EshuApiClient } from "../../api/client";
import { loadCodeFlow, type CodeFlowKind, type CodeFlowQuery } from "../../api/codeWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

interface SubmittedFlow {
  readonly kind: CodeFlowKind;
  readonly query: CodeFlowQuery;
}

export function CodeGraphFlowTab({
  client,
  defaultSymbol,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly defaultSymbol: string;
  readonly repoId: string;
}): React.JSX.Element {
  const [kind, setKind] = useState<CodeFlowKind>("cfg-summary");
  const [language, setLanguage] = useState("");
  const [symbolState, setSymbolState] = useState({ owner: defaultSymbol, value: defaultSymbol });
  const symbol = symbolState.owner === defaultSymbol ? symbolState.value : defaultSymbol;
  const setSymbol = (value: string): void => setSymbolState({ owner: defaultSymbol, value });
  const [filePath, setFilePath] = useState("");
  const [line, setLine] = useState(0);
  const [limit, setLimit] = useState(25);
  const [submitted, setSubmitted] = useState<SubmittedFlow | null>(null);
  const [validation, setValidation] = useState("");
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<readonly number[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);
  const submittedKey = submitted ? JSON.stringify(submitted) : "";
  const resource = useAsyncResource(
    async (signal) => {
      if (!client || !submitted) throw new Error("code flow unavailable");
      return loadCodeFlow(client, submitted.kind, { ...submitted.query, offset }, { signal });
    },
    [client, offset, retryNonce, submittedKey],
    {
      enabled: client !== undefined && submitted !== null,
      fallbackError: "failed to load code flow",
      resetDataOnReload: true,
    },
  );
  const apply = (): void => {
    const message = validateCodeFlow({ offset: 0, repoId });
    setValidation(message);
    if (message !== "") return;
    setOffset(0);
    setHistory([]);
    setSubmitted({
      kind,
      query: { filePath, language, limit, line: line > 0 ? line : undefined, repoId, symbol },
    });
  };
  const clear = (): void => {
    setSubmitted(null);
    setValidation("");
    setFilePath("");
    setOffset(0);
    setHistory([]);
  };
  const rows = resource.data?.rows ?? [];
  return (
    <div className="codegraph-tab-body" data-testid="codegraph-flow">
      <Panel
        sub="Inspect control-flow graphs, program dependence, reaching definitions, and taint paths."
        title="Control and data flow"
      >
        <div className="codegraph-filter-bar">
          <FilterField label="Flow kind">
            <select
              aria-label="Flow kind"
              onChange={(e) => setKind(e.target.value as CodeFlowKind)}
              value={kind}
            >
              {FLOW_KIND_OPTIONS.map((option) => (
                <option key={option.id} value={option.id}>
                  {option.label}
                </option>
              ))}
            </select>
          </FilterField>
          <FilterField label="Language">
            <input
              aria-label="Flow language"
              onChange={(e) => setLanguage(e.target.value)}
              type="text"
              value={language}
            />
          </FilterField>
          <FilterField label="Symbol">
            <input
              aria-label="Flow symbol"
              onChange={(e) => setSymbol(e.target.value)}
              type="text"
              value={symbol}
            />
          </FilterField>
          <FilterField label="File path">
            <input
              aria-label="Flow file path"
              onChange={(e) => setFilePath(e.target.value)}
              type="text"
              value={filePath}
            />
          </FilterField>
          <FilterField label="Line">
            <input
              aria-label="Flow line"
              min={0}
              onChange={(e) => setLine(Number(e.target.value))}
              type="number"
              value={line}
            />
          </FilterField>
          <FilterField label="Limit">
            <input
              aria-label="Flow limit"
              max={100}
              min={1}
              onChange={(e) => setLimit(Number(e.target.value))}
              type="number"
              value={limit}
            />
          </FilterField>
          <FilterActions applyLabel="Load flow" onApply={apply} onClear={clear} />
        </div>
        {validation ? <WorkbenchError error={validation} /> : null}
        {resource.error ? (
          <WorkbenchError
            error={resource.error}
            onRetry={() => setRetryNonce((n) => n + 1)}
            retryLabel="Retry flow"
          />
        ) : null}
        {resource.loading ? <p className="t-mut">Loading code flow…</p> : null}
        {!resource.loading && !resource.error && resource.data ? (
          <>
            <div className="codegraph-badge-row">
              <Badge tone={resource.data.coverageState === "exact" ? "teal" : "warn"}>
                {resource.data.coverageState || "partial"}
              </Badge>
              <span>{resource.data.coverageReason}</span>
            </div>
            {rows.length ? (
              <table className="tbl codegraph-table">
                <thead>
                  <tr>
                    <th>Function</th>
                    <th>File</th>
                    <th>Summary</th>
                    <th>Fact</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row, index) => (
                    <tr key={`${row.functionUid}:${row.functionName}:${index}`}>
                      <td className="mono">{row.functionName}</td>
                      <td className="mono">
                        {row.filePath}
                        {row.line ? `:${row.line}` : ""}
                      </td>
                      <td>{row.summary}</td>
                      <td>{row.factLabel}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            ) : (
              <p className="empty">No code-flow rows returned.</p>
            )}
            <OffsetPagination
              canNext={resource.data.page.nextOffset !== null}
              canPrevious={history.length > 0}
              label="Code flow"
              loading={resource.loading}
              offset={offset}
              onNext={() => {
                const next = resource.data?.page.nextOffset;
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
          </>
        ) : null}
        {!submitted ? (
          <p className="empty">Choose a flow kind and load evidence for the selected repository.</p>
        ) : null}
      </Panel>
    </div>
  );
}
