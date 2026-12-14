// pages/codeGraph/CodeGraphCallChainTab.tsx
// Call-chain and compare-paths panels for /code-graph (#12805). Each panel
// fetches only after Apply, with offset-history pagination.

import { useState } from "react";

import { validateCallChain, validateCompare } from "./codeGraphTabState";
import {
  CheckboxField,
  FilterActions,
  FilterField,
  OffsetPagination,
  WorkbenchError,
  chainLabel,
} from "./CodeGraphWorkbenchShared";
import type { EshuApiClient } from "../../api/client";
import {
  loadCallChain,
  loadComparePaths,
  type CallChainQuery,
  type ComparePathsQuery,
} from "../../api/codeWorkbench";
import { Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export function CodeGraphCallChainTab({
  client,
  defaultStart,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly defaultStart: string;
  readonly repoId: string;
}): React.JSX.Element {
  return (
    <div className="codegraph-tab-body">
      <CallChainPanel client={client} defaultStart={defaultStart} repoId={repoId} />
      <ComparePanel client={client} defaultStart={defaultStart} repoId={repoId} />
    </div>
  );
}

function CallChainPanel({
  client,
  defaultStart,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly defaultStart: string;
  readonly repoId: string;
}): React.JSX.Element {
  const [startState, setStartState] = useState({ owner: defaultStart, value: defaultStart });
  const start = startState.owner === defaultStart ? startState.value : defaultStart;
  const setStart = (value: string): void => setStartState({ owner: defaultStart, value });
  const [end, setEnd] = useState("");
  const [startEntityId, setStartEntityId] = useState("");
  const [endEntityId, setEndEntityId] = useState("");
  const [maxDepth, setMaxDepth] = useState(5);
  const [limit, setLimit] = useState(5);
  const [crossRepo, setCrossRepo] = useState(false);
  const [startRepoId, setStartRepoId] = useState("");
  const [endRepoId, setEndRepoId] = useState("");
  const [submitted, setSubmitted] = useState<CallChainQuery | null>(null);
  const [validation, setValidation] = useState("");
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<readonly number[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);
  const submittedKey = submitted ? JSON.stringify(submitted) : "";
  const resource = useAsyncResource(
    async (signal) => {
      if (!client || !submitted) throw new Error("call chain unavailable");
      return loadCallChain(client, { ...submitted, offset }, { signal });
    },
    [client, offset, retryNonce, submittedKey],
    {
      enabled: client !== undefined && submitted !== null,
      fallbackError: "failed to load call chain",
      resetDataOnReload: true,
    },
  );
  const rows = resource.data?.chains ?? [];
  const apply = (): void => {
    const query: CallChainQuery = {
      crossRepo,
      end,
      endEntityId,
      endRepoId,
      limit,
      maxDepth,
      repoId,
      start,
      startEntityId,
      startRepoId,
    };
    const message = validateCallChain({
      crossRepo,
      end,
      endEntityId,
      endRepoId,
      limit,
      offset: 0,
      repoId,
      start,
      startEntityId,
      startRepoId,
    });
    setValidation(message);
    if (message !== "") return;
    setOffset(0);
    setHistory([]);
    setSubmitted(query);
  };
  const clear = (): void => {
    setSubmitted(null);
    setValidation("");
    setOffset(0);
    setHistory([]);
    setEnd("");
    setStartEntityId("");
    setEndEntityId("");
  };
  return (
    <div data-testid="codegraph-call-chain">
      <Panel sub="POST /api/v0/code/call-chain" title="Call chain">
        <div className="codegraph-filter-bar">
          <FilterField label="Start function">
            <input
              aria-label="Start function"
              onChange={(e) => setStart(e.target.value)}
              type="text"
              value={start}
            />
          </FilterField>
          <FilterField label="End function">
            <input
              aria-label="End function"
              onChange={(e) => setEnd(e.target.value)}
              type="text"
              value={end}
            />
          </FilterField>
          <FilterField label="Start entity ID">
            <input
              aria-label="Start entity ID"
              onChange={(e) => setStartEntityId(e.target.value)}
              type="text"
              value={startEntityId}
            />
          </FilterField>
          <FilterField label="End entity ID">
            <input
              aria-label="End entity ID"
              onChange={(e) => setEndEntityId(e.target.value)}
              type="text"
              value={endEntityId}
            />
          </FilterField>
          <FilterField label="Max depth">
            <input
              aria-label="Call chain max depth"
              max={10}
              min={1}
              onChange={(e) => setMaxDepth(Number(e.target.value))}
              type="number"
              value={maxDepth}
            />
          </FilterField>
          <FilterField label="Limit">
            <input
              aria-label="Call chain limit"
              max={50}
              min={1}
              onChange={(e) => setLimit(Number(e.target.value))}
              type="number"
              value={limit}
            />
          </FilterField>
          <CheckboxField checked={crossRepo} label="Cross repo" onChange={setCrossRepo} />
          <FilterField label="Start repo ID">
            <input
              aria-label="Start repo ID"
              onChange={(e) => setStartRepoId(e.target.value)}
              type="text"
              value={startRepoId}
            />
          </FilterField>
          <FilterField label="End repo ID">
            <input
              aria-label="End repo ID"
              onChange={(e) => setEndRepoId(e.target.value)}
              type="text"
              value={endRepoId}
            />
          </FilterField>
          <FilterActions applyLabel="Run call chain" onApply={apply} onClear={clear} />
        </div>
        {validation ? <WorkbenchError error={validation} /> : null}
        {resource.error ? (
          <WorkbenchError
            error={resource.error}
            onRetry={() => setRetryNonce((n) => n + 1)}
            retryLabel="Retry call chain"
          />
        ) : null}
        {submitted && !client ? (
          <p className="empty">Connect to the Eshu API to run call chains.</p>
        ) : null}
        {resource.loading ? <p className="t-mut">Loading call chains…</p> : null}
        {!resource.loading && !resource.error && resource.data ? (
          rows.length ? (
            <table className="tbl codegraph-table">
              <thead>
                <tr>
                  <th>Chain</th>
                  <th>Depth</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row, index) => (
                  <tr key={`${chainLabel(row.chain)}:${index}`}>
                    <td className="mono">{chainLabel(row.chain)}</td>
                    <td>{row.depth}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="empty">No call chains returned.</p>
          )
        ) : null}
        {submitted && resource.data ? (
          <OffsetPagination
            canNext={resource.data.page.nextOffset !== null}
            canPrevious={history.length > 0}
            label="Call chains"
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
        ) : null}
      </Panel>
    </div>
  );
}

function ComparePanel({
  client,
  defaultStart,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly defaultStart: string;
  readonly repoId: string;
}): React.JSX.Element {
  const [startState, setStartState] = useState({ owner: defaultStart, value: defaultStart });
  const start = startState.owner === defaultStart ? startState.value : defaultStart;
  const setStart = (value: string): void => setStartState({ owner: defaultStart, value });
  const [end, setEnd] = useState("");
  const [startEntityId, setStartEntityId] = useState("");
  const [endEntityId, setEndEntityId] = useState("");
  const [maxDepth, setMaxDepth] = useState(4);
  const [limit, setLimit] = useState(5);
  const [submitted, setSubmitted] = useState<ComparePathsQuery | null>(null);
  const [validation, setValidation] = useState("");
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<readonly number[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);
  const submittedKey = submitted ? JSON.stringify(submitted) : "";
  const resource = useAsyncResource(
    async (signal) => {
      if (!client || !submitted) throw new Error("compare unavailable");
      return loadComparePaths(client, { ...submitted, offset }, { signal });
    },
    [client, offset, retryNonce, submittedKey],
    {
      enabled: client !== undefined && submitted !== null,
      fallbackError: "failed to compare call paths",
      resetDataOnReload: true,
    },
  );
  const rows = resource.data?.paths ?? [];
  const apply = (): void => {
    const message =
      validateCompare({ limit, offset: 0, repoId }) ||
      (start.trim() === "" && startEntityId.trim() === ""
        ? "start or start_entity_id is required"
        : end.trim() === "" && endEntityId.trim() === ""
          ? "end or end_entity_id is required"
          : "");
    setValidation(message);
    if (message !== "") return;
    setOffset(0);
    setHistory([]);
    setSubmitted({ end, endEntityId, limit, maxDepth, repoId, start, startEntityId });
  };
  const clear = (): void => {
    setSubmitted(null);
    setValidation("");
    setOffset(0);
    setHistory([]);
    setEnd("");
  };
  return (
    <div data-testid="codegraph-compare">
      <Panel sub="POST /api/v0/code/call-chain/compare" title="Compare call paths">
        <div className="codegraph-filter-bar">
          <FilterField label="Compare start">
            <input
              aria-label="Compare start"
              onChange={(e) => setStart(e.target.value)}
              type="text"
              value={start}
            />
          </FilterField>
          <FilterField label="Compare end">
            <input
              aria-label="Compare end"
              onChange={(e) => setEnd(e.target.value)}
              type="text"
              value={end}
            />
          </FilterField>
          <FilterField label="Compare start entity ID">
            <input
              aria-label="Compare start entity ID"
              onChange={(e) => setStartEntityId(e.target.value)}
              type="text"
              value={startEntityId}
            />
          </FilterField>
          <FilterField label="Compare end entity ID">
            <input
              aria-label="Compare end entity ID"
              onChange={(e) => setEndEntityId(e.target.value)}
              type="text"
              value={endEntityId}
            />
          </FilterField>
          <FilterField label="Compare max depth">
            <input
              aria-label="Compare max depth"
              max={6}
              min={1}
              onChange={(e) => setMaxDepth(Number(e.target.value))}
              type="number"
              value={maxDepth}
            />
          </FilterField>
          <FilterField label="Compare limit">
            <input
              aria-label="Compare limit"
              max={20}
              min={1}
              onChange={(e) => setLimit(Number(e.target.value))}
              type="number"
              value={limit}
            />
          </FilterField>
          <FilterActions applyLabel="Compare paths" onApply={apply} onClear={clear} />
        </div>
        {validation ? <WorkbenchError error={validation} /> : null}
        {resource.error ? (
          <WorkbenchError
            error={resource.error}
            onRetry={() => setRetryNonce((n) => n + 1)}
            retryLabel="Retry compare"
          />
        ) : null}
        {resource.loading ? <p className="t-mut">Comparing call paths…</p> : null}
        {!resource.loading && !resource.error && resource.data ? (
          rows.length ? (
            <table className="tbl codegraph-table">
              <thead>
                <tr>
                  <th>Path</th>
                  <th>Depth</th>
                  <th>Confidence</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row, index) => (
                  <tr key={`${chainLabel(row.nodes)}:${index}`}>
                    <td className="mono">{chainLabel(row.nodes)}</td>
                    <td>{row.depth}</td>
                    <td>{row.confidence}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="empty">No compared paths returned.</p>
          )
        ) : null}
        {submitted && resource.data ? (
          <OffsetPagination
            canNext={resource.data.page.nextOffset !== null}
            canPrevious={history.length > 0}
            label="Compared paths"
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
        ) : null}
      </Panel>
    </div>
  );
}
