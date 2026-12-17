// pages/codeGraph/CodeGraphCallChainTab.tsx
// End-user call-chain and path-comparison panels for /code-graph (#12805).
// Surfaces human-searchable symbol pickers (populated from the selected
// repository's real symbols), reveals cross-repo pickers only when Cross-repo
// is toggled on, tucks raw entity IDs / depth / limit under "Advanced options",
// and collapses path comparison until needed.

import { useMemo, useState } from "react";

import { CodeGraphComparePanel } from "./CodeGraphComparePanel";
import { validateCallChain } from "./codeGraphTabState";
import {
  CheckboxField,
  FilterActions,
  FilterField,
  OffsetPagination,
  WorkbenchError,
  chainLabel,
} from "./CodeGraphWorkbenchShared";
import type { EshuApiClient } from "../../api/client";
import { loadCallChain, type CallChainQuery } from "../../api/codeWorkbench";
import type { RepoListItem } from "../../api/repoCatalog";
import { Panel } from "../../components/atoms";
import {
  buildRepoPickerOptions,
  StudioEntityPicker,
  type StudioEntityOption,
} from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import type { FindingRow } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { symbolFromFinding } from "../CodeGraphPageSupport";

function buildSymbolPickerOptions(symbols: readonly FindingRow[]): readonly StudioEntityOption[] {
  const seen = new Set<string>();
  const out: StudioEntityOption[] = [];
  for (const row of symbols) {
    const label = symbolFromFinding(row).trim();
    if (label.length === 0 || seen.has(label)) continue;
    seen.add(label);
    const meta = row.filePath?.trim() || row.detail.trim();
    out.push({
      keywords: [row.entityId ?? "", row.filePath ?? "", row.language ?? ""],
      label,
      subtitle: meta !== "" && meta !== label ? meta : undefined,
      value: label,
    });
  }
  return out;
}

export function CodeGraphCallChainTab({
  client,
  defaultStart,
  repoId,
  repositories = [],
  symbols = [],
}: {
  readonly client?: EshuApiClient;
  readonly defaultStart: string;
  readonly repoId: string;
  readonly repositories?: readonly RepoListItem[];
  readonly symbols?: readonly FindingRow[];
}): React.JSX.Element {
  const symbolOptions = useMemo(() => buildSymbolPickerOptions(symbols), [symbols]);
  const repoOptions = useMemo(() => buildRepoPickerOptions(repositories), [repositories]);
  return (
    <div className="codegraph-tab-body">
      <CallChainPanel
        client={client}
        defaultStart={defaultStart}
        repoId={repoId}
        repoOptions={repoOptions}
        symbolOptions={symbolOptions}
      />
      <details className="codegraph-compare-disclosure">
        <summary className="codegraph-compare-summary">
          <span>Compare alternative call paths</span>
          <span className="codegraph-disclosure-hint">
            Side-by-side comparison of candidate paths between two symbols
          </span>
        </summary>
        <div className="codegraph-compare-body">
          <CodeGraphComparePanel
            client={client}
            defaultStart={defaultStart}
            repoId={repoId}
            symbolOptions={symbolOptions}
          />
        </div>
      </details>
    </div>
  );
}

function CallChainPanel({
  client,
  defaultStart,
  repoId,
  repoOptions,
  symbolOptions,
}: {
  readonly client?: EshuApiClient;
  readonly defaultStart: string;
  readonly repoId: string;
  readonly repoOptions: readonly StudioEntityOption[];
  readonly symbolOptions: readonly StudioEntityOption[];
}): React.JSX.Element {
  const [startState, setStartState] = useState({ owner: defaultStart, value: defaultStart });
  const start = startState.owner === defaultStart ? startState.value : defaultStart;
  const setStart = (value: string): void => setStartState({ owner: defaultStart, value });
  const [startQuery, setStartQuery] = useState("");
  const [end, setEnd] = useState("");
  const [endQuery, setEndQuery] = useState("");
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
    const resolvedStart = (startQuery.trim() || start.trim()).trim();
    const resolvedEnd = (endQuery.trim() || end.trim()).trim();
    const query: CallChainQuery = {
      crossRepo,
      end: resolvedEnd,
      endEntityId,
      endRepoId: crossRepo ? endRepoId : "",
      limit,
      maxDepth,
      repoId,
      start: resolvedStart,
      startEntityId,
      startRepoId: crossRepo ? startRepoId : "",
    };
    const message = validateCallChain({
      crossRepo,
      end: resolvedEnd,
      endEntityId,
      endRepoId: crossRepo ? endRepoId : "",
      limit,
      offset: 0,
      repoId,
      start: resolvedStart,
      startEntityId,
      startRepoId: crossRepo ? startRepoId : "",
    });
    setValidation(message);
    if (message !== "") return;
    setStart(resolvedStart);
    setEnd(resolvedEnd);
    setStartQuery("");
    setEndQuery("");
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
    setEndQuery("");
    setStartQuery("");
    setStartEntityId("");
    setEndEntityId("");
    setStartRepoId("");
    setEndRepoId("");
    setCrossRepo(false);
  };
  const advancedCount = [
    startEntityId,
    endEntityId,
    maxDepth !== 5 ? String(maxDepth) : "",
    limit !== 5 ? String(limit) : "",
  ].filter((value) => value.trim().length > 0).length;

  return (
    <div data-testid="codegraph-call-chain">
      <Panel
        sub="Trace how one function or method reaches another across this repository."
        title="Trace call chain"
      >
        <div className="codegraph-primary-form">
          <div className="codegraph-picker-field">
            <StudioEntityPicker
              allowCustom
              ariaLabel="Start function"
              emptyMessage="Type any function name and press Enter."
              id="cg-callchain-start"
              label="Start function"
              onChange={(value) => {
                setStart(value);
                setStartQuery("");
              }}
              onQueryChange={setStartQuery}
              options={symbolOptions}
              placeholder="Pick or type a starting function…"
              value={start}
            />
          </div>
          <div className="codegraph-picker-field">
            <StudioEntityPicker
              allowCustom
              ariaLabel="End function"
              emptyMessage="Type any target function name and press Enter."
              id="cg-callchain-end"
              label="End function"
              onChange={(value) => {
                setEnd(value);
                setEndQuery("");
              }}
              onQueryChange={setEndQuery}
              options={symbolOptions}
              placeholder="Pick or type a target function…"
              value={end}
            />
          </div>
          <CheckboxField checked={crossRepo} label="Cross-repo" onChange={setCrossRepo} />
          <FilterActions applyLabel="Run call chain" onApply={apply} onClear={clear} />
        </div>

        {crossRepo ? (
          <div className="codegraph-crossrepo-row">
            <div className="codegraph-picker-field">
              <StudioEntityPicker
                allowCustom
                emptyMessage="Type a repository name or canonical ID."
                id="cg-callchain-start-repo"
                label="Start repository"
                onChange={setStartRepoId}
                options={repoOptions}
                placeholder="Search start repository…"
                value={startRepoId}
              />
            </div>
            <div className="codegraph-picker-field">
              <StudioEntityPicker
                allowCustom
                emptyMessage="Type a repository name or canonical ID."
                id="cg-callchain-end-repo"
                label="End repository"
                onChange={setEndRepoId}
                options={repoOptions}
                placeholder="Search target repository…"
                value={endRepoId}
              />
            </div>
          </div>
        ) : null}

        <details className="codegraph-advanced">
          <summary className="codegraph-advanced-summary">
            <span>Advanced options</span>
            <span className="codegraph-disclosure-hint">
              {advancedCount > 0
                ? `${advancedCount} custom setting${advancedCount === 1 ? "" : "s"}`
                : `Depth ${maxDepth} · Limit ${limit} · Optional entity IDs`}
            </span>
          </summary>
          <div className="codegraph-filter-bar codegraph-advanced-grid">
            <FilterField label="Start entity ID">
              <input
                aria-label="Start entity ID"
                onChange={(e) => setStartEntityId(e.target.value)}
                placeholder="Optional exact graph entity ID"
                type="text"
                value={startEntityId}
              />
            </FilterField>
            <FilterField label="End entity ID">
              <input
                aria-label="End entity ID"
                onChange={(e) => setEndEntityId(e.target.value)}
                placeholder="Optional exact graph entity ID"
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
          </div>
        </details>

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
