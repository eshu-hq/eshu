// pages/codeGraph/CodeGraphHintsTab.tsx
// Semantic code hints with cursor-stack pagination (#12805).

import { useState } from "react";

import { validateSemanticHints } from "./codeGraphTabState";
import {
  CursorPagination,
  FilterActions,
  FilterField,
  WorkbenchError,
} from "./CodeGraphWorkbenchShared";
import type { EshuApiClient } from "../../api/client";
import { loadSemanticCodeHints, type SemanticCodeHintsQuery } from "../../api/codeWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export function CodeGraphHintsTab({
  client,
  entityId,
  repoId,
}: {
  readonly client?: EshuApiClient;
  readonly entityId: string;
  readonly repoId: string;
}): React.JSX.Element {
  const [repoState, setRepoState] = useState({ owner: repoId, value: repoId });
  const repo = repoState.owner === repoId ? repoState.value : repoId;
  const setRepo = (value: string): void => setRepoState({ owner: repoId, value });
  const [hintType, setHintType] = useState("");
  const [query, setQuery] = useState("");
  const [entityState, setEntityState] = useState({ owner: entityId, value: entityId });
  const targetEntityId = entityState.owner === entityId ? entityState.value : entityId;
  const setTargetEntityId = (value: string): void => setEntityState({ owner: entityId, value });
  const [relativePath, setRelativePath] = useState("");
  const [limit, setLimit] = useState(25);
  const [submitted, setSubmitted] = useState<SemanticCodeHintsQuery | null>(null);
  const [validation, setValidation] = useState("");
  const [cursorStack, setCursorStack] = useState<readonly string[]>([""]);
  const [retryNonce, setRetryNonce] = useState(0);
  const cursor = cursorStack[cursorStack.length - 1] ?? "";
  const submittedKey = submitted ? JSON.stringify(submitted) : "";
  const resource = useAsyncResource(
    async (signal) => {
      if (!client || !submitted) throw new Error("semantic hints unavailable");
      return loadSemanticCodeHints(
        client,
        { ...submitted, cursor: cursor || undefined },
        { signal },
      );
    },
    [client, cursor, retryNonce, submittedKey],
    {
      enabled: client !== undefined && submitted !== null,
      fallbackError: "failed to load semantic code hints",
      resetDataOnReload: true,
    },
  );
  const apply = (): void => {
    const hasFilter =
      repo.trim() !== "" ||
      targetEntityId.trim() !== "" ||
      hintType.trim() !== "" ||
      query.trim() !== "" ||
      relativePath.trim() !== "";
    const message = validateSemanticHints({ cursor: "", hasFilter, limit });
    setValidation(message);
    if (message !== "") return;
    setCursorStack([""]);
    setSubmitted({
      entityId: targetEntityId,
      hintType,
      limit,
      query,
      relativePath,
      repo,
    });
  };
  const clear = (): void => {
    setSubmitted(null);
    setValidation("");
    setCursorStack([""]);
    setQuery("");
    setHintType("");
  };
  const rows = resource.data?.hints ?? [];
  return (
    <div className="codegraph-tab-body" data-testid="codegraph-hints">
      <Panel
        sub="Optional semantic annotations kept separate from deterministic graph truth."
        title="Semantic code hints"
      >
        <p className="t-mut">
          Opt-in non-canonical hints. They stay separate from deterministic graph truth.
        </p>
        <div className="codegraph-filter-bar">
          <FilterField label="Repository">
            <input
              aria-label="Hint repository"
              onChange={(e) => setRepo(e.target.value)}
              type="text"
              value={repo}
            />
          </FilterField>
          <FilterField label="Entity ID">
            <input
              aria-label="Hint entity ID"
              onChange={(e) => setTargetEntityId(e.target.value)}
              type="text"
              value={targetEntityId}
            />
          </FilterField>
          <FilterField label="Hint type">
            <input
              aria-label="Hint type"
              onChange={(e) => setHintType(e.target.value)}
              type="text"
              value={hintType}
            />
          </FilterField>
          <FilterField label="Search">
            <input
              aria-label="Hint search"
              onChange={(e) => setQuery(e.target.value)}
              type="search"
              value={query}
            />
          </FilterField>
          <FilterField label="Relative path">
            <input
              aria-label="Hint relative path"
              onChange={(e) => setRelativePath(e.target.value)}
              type="text"
              value={relativePath}
            />
          </FilterField>
          <FilterField label="Limit">
            <input
              aria-label="Hint limit"
              max={200}
              min={1}
              onChange={(e) => setLimit(Number(e.target.value))}
              type="number"
              value={limit}
            />
          </FilterField>
          <FilterActions applyLabel="Load hints" onApply={apply} onClear={clear} />
        </div>
        {validation ? <WorkbenchError error={validation} /> : null}
        {resource.error ? (
          <WorkbenchError
            error={resource.error}
            onRetry={() => setRetryNonce((n) => n + 1)}
            retryLabel="Retry hints"
          />
        ) : null}
        {resource.loading ? <p className="t-mut">Loading semantic code hints…</p> : null}
        {!resource.loading && !resource.error && resource.data ? (
          rows.length ? (
            <table className="tbl codegraph-table">
              <thead>
                <tr>
                  <th>Hint</th>
                  <th>Type</th>
                  <th>Target</th>
                  <th>Observed</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={row.factId || row.hintText}>
                    <td>{row.hintText || row.factId}</td>
                    <td>
                      <Badge tone="violet">{row.hintType || "hint"}</Badge>
                    </td>
                    <td className="mono">{row.target}</td>
                    <td>{row.observedAt}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="empty">No semantic code hints returned.</p>
          )
        ) : null}
        {submitted && resource.data ? (
          <CursorPagination
            canNext={resource.data.nextCursor !== ""}
            canPrevious={cursorStack.length > 1}
            label="Hints"
            loading={resource.loading}
            onNext={() => {
              const next = resource.data?.nextCursor;
              if (!next) return;
              setCursorStack((stack) => [...stack, next]);
            }}
            onPrevious={() =>
              setCursorStack((stack) => (stack.length > 1 ? stack.slice(0, -1) : stack))
            }
            pageIndex={cursorStack.length - 1}
          />
        ) : null}
        {!submitted ? (
          <p className="empty">Load hints for the selected repository or entity.</p>
        ) : null}
      </Panel>
    </div>
  );
}
