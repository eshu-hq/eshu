// pages/codeGraph/CodeGraphComparePanel.tsx
// Collapsible alternative call-path comparison panel for /code-graph (#12805).
// Extracted from CodeGraphCallChainTab.tsx so both panels stay well under the
// 500-line file-size cap.

import { useState } from "react";

import { validateCompare } from "./codeGraphTabState";
import {
  FilterActions,
  FilterField,
  OffsetPagination,
  WorkbenchError,
  chainLabel,
} from "./CodeGraphWorkbenchShared";
import type { EshuApiClient } from "../../api/client";
import { loadComparePaths, type ComparePathsQuery } from "../../api/codeWorkbench";
import { StudioEntityPicker, type StudioEntityOption } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export function CodeGraphComparePanel({
  client,
  defaultStart,
  repoId,
  symbolOptions,
}: {
  readonly client?: EshuApiClient;
  readonly defaultStart: string;
  readonly repoId: string;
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
    const resolvedStart = (startQuery.trim() || start.trim()).trim();
    const resolvedEnd = (endQuery.trim() || end.trim()).trim();
    const message =
      validateCompare({ limit, offset: 0, repoId }) ||
      (resolvedStart === "" && startEntityId.trim() === ""
        ? "start or start_entity_id is required"
        : resolvedEnd === "" && endEntityId.trim() === ""
          ? "end or end_entity_id is required"
          : "");
    setValidation(message);
    if (message !== "") return;
    setStart(resolvedStart);
    setEnd(resolvedEnd);
    setStartQuery("");
    setEndQuery("");
    setOffset(0);
    setHistory([]);
    setSubmitted({
      end: resolvedEnd,
      endEntityId,
      limit,
      maxDepth,
      repoId,
      start: resolvedStart,
      startEntityId,
    });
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
  };
  return (
    <div data-testid="codegraph-compare">
      <div className="codegraph-primary-form">
        <div className="codegraph-picker-field">
          <StudioEntityPicker
            allowCustom
            emptyMessage="Type any function name and press Enter."
            id="cg-compare-start"
            label="Compare start"
            onChange={(value) => {
              setStart(value);
              setStartQuery("");
            }}
            onQueryChange={setStartQuery}
            options={symbolOptions}
            placeholder="Pick or type start symbol…"
            value={start}
          />
        </div>
        <div className="codegraph-picker-field">
          <StudioEntityPicker
            allowCustom
            emptyMessage="Type any target symbol and press Enter."
            id="cg-compare-end"
            label="Compare end"
            onChange={(value) => {
              setEnd(value);
              setEndQuery("");
            }}
            onQueryChange={setEndQuery}
            options={symbolOptions}
            placeholder="Pick or type target symbol…"
            value={end}
          />
        </div>
        <FilterActions applyLabel="Compare paths" onApply={apply} onClear={clear} />
      </div>

      <details className="codegraph-advanced">
        <summary className="codegraph-advanced-summary">
          <span>Advanced options</span>
          <span className="codegraph-disclosure-hint">
            Depth {maxDepth} · Limit {limit} · Optional entity IDs
          </span>
        </summary>
        <div className="codegraph-filter-bar codegraph-advanced-grid">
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
        </div>
      </details>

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
    </div>
  );
}
