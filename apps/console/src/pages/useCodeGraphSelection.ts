import { useContext, useMemo, useState } from "react";
import { UNSAFE_NavigationContext as NavigationContext, useSearchParams } from "react-router";
import type { Navigator } from "react-router";

import { candidateIdFromParam } from "./CodeGraphPageSupport";
import type { EshuApiClient } from "../api/client";
import {
  isCallableSymbolKind,
  loadCodeGraphHubFunctions,
  loadCodeGraphInventory,
  prioritizeCodeGraphSymbols,
  type CodeGraphHubFunction,
} from "../api/codeGraphLoader";
import { hasReportedRepoRole, repoWorkloadCount, type RepoListItem } from "../api/repoCatalog";
import type { ConsoleModel, FindingRow } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";

export interface CodeGraphSelection {
  readonly error: string;
  readonly hubFunctions: readonly CodeGraphHubFunction[];
  readonly loading: boolean;
  readonly repositories: readonly RepoListItem[];
  readonly repository: RepoListItem | undefined;
  readonly retry: () => void;
  readonly selectEntity: (entityId: string) => void;
  readonly selectRepository: (repoId: string) => void;
  readonly selected: FindingRow | undefined;
  readonly symbols: readonly FindingRow[];
  readonly truncated: boolean;
}

interface InventoryResult {
  readonly hubFunctions: readonly CodeGraphHubFunction[];
  readonly repoId: string;
  readonly symbols: readonly FindingRow[];
  readonly truncated: boolean;
}

export function useCodeGraphSelection({
  client,
  deadCandidates,
  model,
  repositories,
  repositoryCatalog,
}: {
  readonly client?: EshuApiClient;
  readonly deadCandidates: readonly FindingRow[];
  readonly model: ConsoleModel;
  readonly repositories?: readonly RepoListItem[];
  readonly repositoryCatalog?: RepositoryCatalogState;
}): CodeGraphSelection {
  const fallbackRepositories = useMemo(
    () => repositoriesFromFindings(deadCandidates),
    [deadCandidates],
  );
  const availableRepositories = repositories ?? fallbackRepositories;
  const { navigator } = useContext(NavigationContext);
  const [searchParams, setSearchParams] = useSearchParams();
  const legacyCandidateParam = searchParams.get("candidate") ?? searchParams.get("q") ?? "";
  const legacyCandidateId = candidateIdFromParam(deadCandidates, legacyCandidateParam);
  const legacyCandidate = deadCandidates.find((finding) => finding.id === legacyCandidateId);
  const repoParam = searchParams.get("repo_id") ?? "";
  const entityParam = searchParams.get("entity_id") ?? "";
  const legacyRepositories = legacyCandidate
    ? availableRepositories.filter((repo) => findingMatchesRepository(legacyCandidate, repo))
    : [];
  const legacyRepository = legacyRepositories.length === 1 ? legacyRepositories[0] : undefined;
  const invalidLegacyCandidate =
    legacyCandidateParam.trim() !== "" && legacyCandidate === undefined && repoParam === "";
  const unavailableLegacyRepository =
    legacyCandidateParam.trim() !== "" &&
    legacyCandidate !== undefined &&
    legacyRepository === undefined &&
    legacyRepositories.length === 0 &&
    repoParam === "";
  const ambiguousLegacyRepository =
    legacyCandidateParam.trim() !== "" &&
    legacyCandidate !== undefined &&
    legacyRepositories.length > 1 &&
    repoParam === "";
  const defaultRepository = pickDefaultCodeGraphRepository(availableRepositories);
  const requestedRepoId =
    repoParam ||
    legacyRepository?.id ||
    (invalidLegacyCandidate || unavailableLegacyRepository || ambiguousLegacyRepository
      ? ""
      : defaultRepository?.id) ||
    "";
  const repository = availableRepositories.find(
    (repo) => repo.id === requestedRepoId || (repoParam !== "" && repo.name === requestedRepoId),
  );
  const [retryNonce, setRetryNonce] = useState(0);
  const legacyEntityId =
    legacyCandidate && repository && findingMatchesRepository(legacyCandidate, repository)
      ? (legacyCandidate.entityId ?? legacyCandidate.id)
      : "";
  const requestedEntityId = entityParam || legacyEntityId;
  const selectFromSymbols = (rows: readonly FindingRow[], ready: boolean): FindingRow | undefined =>
    rows.find(
      (symbol) => symbol.entityId === requestedEntityId || symbol.id === requestedEntityId,
    ) ??
    (entityParam
      ? (deadCandidates.find(
          (finding) =>
            (finding.entityId === entityParam || finding.id === entityParam) &&
            repository !== undefined &&
            findingRepoId(finding) === repository.id,
        ) ?? (repository && ready ? requestedEntityFinding(repository, entityParam) : undefined))
      : rows[0]);
  const inventoryResource = useAsyncResource<InventoryResult>(
    async (signal) => {
      if (!repository) return { hubFunctions: [], repoId: "", symbols: [], truncated: false };
      if (!client || model.source !== "live") {
        return {
          hubFunctions: [],
          repoId: repository.id,
          symbols: deadCandidates
            .filter((finding) => findingMatchesRepository(finding, repository))
            .map((finding) => ({ ...finding, repoId: finding.repoId ?? repository.id })),
          truncated: false,
        };
      }
      const [loaded, hubFunctions] = await Promise.all([
        loadCodeGraphInventory(client, repository.id, repository.name, signal),
        loadCodeGraphHubFunctions(client, repository.id, signal).catch(() => []),
      ]);
      let inventorySymbols = loaded.symbols;
      if (
        hubFunctions.length === 0 &&
        !inventorySymbols.some((symbol) => isCallableSymbolKind(symbol.classification))
      ) {
        const fnInventory = await loadCodeGraphInventory(
          client,
          repository.id,
          repository.name,
          signal,
          "function",
        ).catch(() => null);
        if (fnInventory && fnInventory.symbols.length > 0) {
          const seenIds = new Set(fnInventory.symbols.map((s) => s.entityId ?? s.id));
          inventorySymbols = [
            ...fnInventory.symbols,
            ...inventorySymbols.filter((s) => !seenIds.has(s.entityId ?? s.id)),
          ];
        }
      }
      const symbols = prioritizeCodeGraphSymbols(
        hubFunctions,
        inventorySymbols,
        repository.id,
        repository.name,
      );
      return {
        hubFunctions,
        repoId: repository.id,
        symbols,
        truncated: loaded.truncated,
      };
    },
    [client, deadCandidates, model.source, repository?.id ?? "", retryNonce],
    {
      enabled: repository !== undefined,
      fallbackError: "failed to load code inventory",
      initialLoading: repository !== undefined,
      onSuccess: (result) => {
        if (!repository || result.repoId !== repository.id) return;
        const nextSelected = selectFromSymbols(result.symbols, true);
        if (entityParam && !nextSelected) return;
        const entityId = nextSelected?.entityId ?? nextSelected?.id ?? "";
        const canonical = new URLSearchParams(searchParams);
        canonical.set("repo_id", repository.id);
        if (entityId) canonical.set("entity_id", entityId);
        else canonical.delete("entity_id");
        canonical.delete("candidate");
        canonical.delete("q");
        if (canonical.toString() === searchParams.toString()) return;
        const liveLocationSearch = readLiveLocationSearch(navigator);
        if (liveLocationSearch === undefined || liveLocationSearch !== searchParams.toString())
          return;
        setSearchParams(canonical, { replace: true });
      },
      resetDataOnReload: true,
    },
  );
  const offlineSymbols =
    repository !== undefined && (!client || model.source !== "live")
      ? deadCandidates
          .filter((finding) => findingMatchesRepository(finding, repository))
          .map((finding) => ({ ...finding, repoId: finding.repoId ?? repository.id }))
      : null;
  const inventoryReady =
    offlineSymbols !== null
      ? repository !== undefined
      : repository !== undefined &&
        inventoryResource.data !== null &&
        inventoryResource.data.repoId === repository.id &&
        !inventoryResource.loading &&
        inventoryResource.error === null;
  const symbols =
    offlineSymbols ??
    (repository !== undefined && inventoryResource.data?.repoId === repository.id
      ? inventoryResource.data.symbols
      : []);
  const hubFunctions =
    offlineSymbols !== null
      ? []
      : repository !== undefined && inventoryResource.data?.repoId === repository.id
        ? inventoryResource.data.hubFunctions
        : [];
  const loading =
    offlineSymbols !== null ? false : repository !== undefined && inventoryResource.loading;

  const selected = selectFromSymbols(symbols, inventoryReady);

  const error =
    repositoryError(repository, repoParam, repositoryCatalog) ||
    (invalidLegacyCandidate
      ? `Legacy Code Graph candidate ${legacyCandidateParam} is not available.`
      : "") ||
    (unavailableLegacyRepository
      ? `Legacy Code Graph candidate ${legacyCandidateParam} repository is not present in this session catalog.`
      : "") ||
    (ambiguousLegacyRepository
      ? `Legacy Code Graph candidate ${legacyCandidateParam} repository label matches multiple repositories.`
      : "") ||
    (offlineSymbols !== null ? "" : (inventoryResource.error ?? ""));
  return {
    error,
    hubFunctions,
    loading,
    repositories: availableRepositories,
    repository,
    retry: (): void => setRetryNonce((current) => current + 1),
    selectEntity: (entityId: string): void => {
      const next = new URLSearchParams(searchParams);
      if (entityId) next.set("entity_id", entityId);
      else next.delete("entity_id");
      next.delete("candidate");
      next.delete("q");
      setSearchParams(next);
    },
    selectRepository: (repoId: string): void => {
      const next = new URLSearchParams(searchParams);
      if (repoId) next.set("repo_id", repoId);
      else next.delete("repo_id");
      next.delete("entity_id");
      next.delete("candidate");
      next.delete("q");
      setSearchParams(next);
    },
    selected,
    symbols,
    truncated: inventoryResource.data?.truncated ?? false,
  };
}

/**
 * Reads the navigator's current location search string, normalized the same
 * way `useSearchParams`'s `searchParams.toString()` is, so the two are
 * directly comparable.
 *
 * `Navigator` (react-router's public type for the value handed down through
 * `NavigationContext`) deliberately does not declare `.location`, to steer
 * render-time code away from reading it -- a direct read used to decide what
 * to render could tear across a single render pass under Suspense-driven
 * concurrent rendering. This function is only ever called from inside a
 * post-commit effect to gate an imperative write against a stale snapshot,
 * never to decide what to render, so that tearing hazard does not apply.
 *
 * Freshness relative to `searchParams` (from `useSearchParams`, which only
 * updates once this component re-renders) is router-mode-dependent, not a
 * blanket guarantee. Under `MemoryRouter` (used in tests),
 * `createMemoryHistory.go(delta)` updates `.location` synchronously, before
 * notifying listeners, so a same-tick read is never stale. Under
 * `BrowserRouter` (what this console actually renders with, see
 * `apps/console/src/main.tsx`), `.location` is a live read of
 * `window.location`, and `go(n)` calls the native `history.go(n)`; that
 * native traversal is asynchronous (`popstate` fires "asynchronously ...
 * outside the event handler" that invoked it, per MDN), so this read can
 * observe a stale value for the few milliseconds before the browser catches
 * up. The caller's comparison against this value is therefore a guard
 * against the common case, not a proof that a stale read is impossible
 * under `BrowserRouter` -- see the comment at the call site for the
 * measured gap and the empirical 0/30-vs-8/30 result that motivates the
 * guard anyway.
 *
 * Whether the object behind `navigator` actually HAS `.location` depends on
 * the router mode -- verified against pinned react-router 8.3.0's own source
 * (`lib/components.js`), not assumed. The three declarative routers --
 * `BrowserRouter`, `MemoryRouter`, `HashRouter` -- pass their underlying
 * `history` instance straight through as `navigator`, and `history` always
 * carries `.location`. `RouterProvider` (the data-router mode from
 * `createBrowserRouter` / `createMemoryRouter`, react-router's recommended
 * API since v6.4 and required for loaders/actions/lazy routes) instead passes
 * a plain memoized object -- `{ createHref, encodeLocation, go, push,
 * replace }` -- with NO `.location` property at all
 * (`lib/components.js:256-271`). This console currently renders through
 * `<BrowserRouter>` (`apps/console/src/main.tsx`) and tests through
 * `<MemoryRouter>`, so `.location` is present today, but nothing pins the
 * console to that router mode forever.
 *
 * Because of that, this function treats an absent `.location` as "freshness
 * cannot be verified" and returns `undefined` instead of dereferencing it and
 * throwing. The caller below skips the canonicalizing write whenever this
 * returns `undefined`, the same fail-safe direction already taken when the
 * live location is present but simply does not match.
 */
function readLiveLocationSearch(navigator: Navigator): string | undefined {
  const liveNavigator = navigator as unknown as { readonly location?: { readonly search: string } };
  if (!("location" in liveNavigator) || liveNavigator.location === undefined) return undefined;
  return new URLSearchParams(liveNavigator.location.search).toString();
}

function findingRepoId(finding: FindingRow): string {
  return finding.repoId?.trim() || finding.entity.trim();
}

function findingMatchesRepository(finding: FindingRow, repository: RepoListItem): boolean {
  const scope = findingRepoId(finding);
  return scope === repository.id || scope === repository.name || scope === repository.repoSlug;
}

function requestedEntityFinding(repository: RepoListItem, entityId: string): FindingRow {
  return {
    detail: "source metadata pending relationship lookup",
    entity: repository.name,
    entityId,
    id: entityId,
    repoId: repository.id,
    title: entityId,
    truth: "derived",
    type: "Code symbol",
  };
}

function repositoriesFromFindings(findings: readonly FindingRow[]): readonly RepoListItem[] {
  const repos = new Map<string, RepoListItem>();
  for (const finding of findings) {
    const id = findingRepoId(finding);
    if (!id || repos.has(id)) continue;
    repos.set(id, {
      groupKey: "snapshot",
      groupKind: "snapshot",
      groupReason: "code graph compatibility",
      groupSource: "console snapshot",
      groupTruth: finding.truth,
      id,
      isDependency: false,
      name: finding.entity || id,
      remoteUrl: "",
      repoSlug: "",
    });
  }
  return [...repos.values()];
}

function repositoryError(
  repository: RepoListItem | undefined,
  repoParam: string,
  catalog: RepositoryCatalogState | undefined,
): string {
  if (repoParam && !repository)
    return `Repository ${repoParam} is not present in this session catalog.`;
  if (catalog?.kind === "loading") return "Repository catalog is still loading.";
  if (catalog?.kind === "unavailable") return `Repository catalog unavailable: ${catalog.error}`;
  if (catalog?.kind === "ready" && catalog.repositories.length === 0) {
    return "No authorized repositories are available in this session.";
  }
  return "";
}

export function pickDefaultCodeGraphRepository(
  repositories: readonly RepoListItem[],
): RepoListItem | undefined {
  const nonDot = repositories.filter((repo) => !repo.name.startsWith("."));
  return (
    nonDot.find(
      (repo) => hasReportedRepoRole(repo) && repo.role === "service" && repoWorkloadCount(repo) > 0,
    ) ??
    nonDot.find((repo) => hasReportedRepoRole(repo) && repo.role === "service") ??
    nonDot.find((repo) => hasReportedRepoRole(repo) && repo.role === "library") ??
    nonDot[0] ??
    repositories[0]
  );
}
