import { useMemo, useState } from "react";

import { symbolFromFinding } from "./CodeGraphPageSupport";
import type { RepoListItem } from "../api/repoCatalog";
import type { FindingRow } from "../console/types";

export function CodeGraphSelectors({
  loading,
  onEntityChange,
  onRepositoryChange,
  repositories,
  selectedEntityId,
  selectedRepositoryId,
  symbols,
}: {
  readonly loading: boolean;
  readonly onEntityChange: (entityId: string) => void;
  readonly onRepositoryChange: (repoId: string) => void;
  readonly repositories: readonly RepoListItem[];
  readonly selectedEntityId: string;
  readonly selectedRepositoryId: string;
  readonly symbols: readonly FindingRow[];
}): React.JSX.Element {
  const [repositoryQuery, setRepositoryQuery] = useState("");
  const [symbolQueryState, setSymbolQueryState] = useState({
    repoId: selectedRepositoryId,
    value: "",
  });
  const symbolQuery =
    symbolQueryState.repoId === selectedRepositoryId ? symbolQueryState.value : "";
  const setSymbolQuery = (value: string): void =>
    setSymbolQueryState({ repoId: selectedRepositoryId, value });
  const visibleRepositories = useMemo(
    () =>
      filterWithSelection(
        repositories,
        repositoryQuery,
        selectedRepositoryId,
        (repository) => `${repository.name} ${repository.repoSlug} ${repository.id}`,
        (repository) => repository.id,
      ),
    [repositories, repositoryQuery, selectedRepositoryId],
  );
  const visibleSymbols = useMemo(
    () =>
      filterWithSelection(
        symbols,
        symbolQuery,
        selectedEntityId,
        (symbol) => `${symbolFromFinding(symbol)} ${symbol.filePath ?? ""}`,
        (symbol) => symbol.entityId ?? symbol.id,
      ),
    [selectedEntityId, symbolQuery, symbols],
  );
  const selectFirstMatchingRepository = (): void => {
    const needle = repositoryQuery.trim().toLowerCase();
    if (!needle) return;
    const exact = repositories.find(
      (repo) =>
        repo.name.toLowerCase() === needle ||
        repo.repoSlug.toLowerCase() === needle ||
        repo.id.toLowerCase() === needle,
    );
    const match = exact ?? visibleRepositories.find((repo) => repo.id !== selectedRepositoryId);
    if (!match) return;
    setSymbolQuery("");
    onRepositoryChange(match.id);
  };
  const selectFirstMatchingSymbol = (): void => {
    const needle = symbolQuery.trim().toLowerCase();
    if (!needle) return;
    const exact = symbols.find((sym) => symbolFromFinding(sym).toLowerCase() === needle);
    const match =
      exact ?? visibleSymbols.find((sym) => (sym.entityId ?? sym.id) !== selectedEntityId);
    const matchId = match?.entityId ?? match?.id ?? "";
    if (!matchId) return;
    onEntityChange(matchId);
  };
  return (
    <div className="codegraph-selectors">
      <div className="codegraph-selector-group">
        <span className="codegraph-selector-label">Repository</span>
        <div className="codegraph-selector-pair">
          <input
            aria-label="Search repositories"
            className="code-repo-select mono"
            placeholder="Search repositories…"
            type="search"
            value={repositoryQuery}
            onChange={(event) => setRepositoryQuery(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                selectFirstMatchingRepository();
              }
            }}
          />
          <select
            aria-label="Repository"
            className="code-repo-select mono"
            value={selectedRepositoryId}
            onChange={(event) => {
              setSymbolQuery("");
              onRepositoryChange(event.target.value);
            }}
          >
            {repositories.length === 0 ? <option value="">No repositories available</option> : null}
            {repositories.length > 0 && !selectedRepositoryId ? (
              <option value="">Requested repository unavailable</option>
            ) : null}
            {visibleRepositories.map((repository) => (
              <option key={repository.id} value={repository.id}>
                {repository.name}
              </option>
            ))}
          </select>
        </div>
      </div>
      <div className="codegraph-selector-group">
        <span className="codegraph-selector-label">Symbol</span>
        <div className="codegraph-selector-pair">
          <input
            aria-label="Search symbols"
            className="code-repo-select mono"
            disabled={!selectedRepositoryId || loading || symbols.length === 0}
            placeholder="Search symbols…"
            type="search"
            value={symbolQuery}
            onChange={(event) => setSymbolQuery(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                selectFirstMatchingSymbol();
              }
            }}
          />
          <select
            aria-label="Symbol"
            className="code-repo-select mono"
            disabled={!selectedRepositoryId || loading || symbols.length === 0}
            value={selectedEntityId}
            onChange={(event) => onEntityChange(event.target.value)}
          >
            {loading ? <option value="">Loading symbols…</option> : null}
            {!loading && symbols.length === 0 ? (
              <option value="">No symbols available</option>
            ) : null}
            {!loading && symbols.length > 0 && !selectedEntityId ? (
              <option value="">Requested symbol unavailable</option>
            ) : null}
            {visibleSymbols.map((symbol) => (
              <option key={symbol.entityId ?? symbol.id} value={symbol.entityId ?? symbol.id}>
                {symbolFromFinding(symbol)}
              </option>
            ))}
          </select>
        </div>
      </div>
    </div>
  );
}

function filterWithSelection<T>(
  rows: readonly T[],
  query: string,
  selectedId: string,
  searchText: (row: T) => string,
  rowId: (row: T) => string,
): readonly T[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return rows;
  return rows.filter(
    (row) => rowId(row) === selectedId || searchText(row).toLowerCase().includes(needle),
  );
}
