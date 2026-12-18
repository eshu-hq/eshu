// pages/CodeGraphPage.tsx
// Zero-effect multi-tab code-analysis workbench (#12805):
// Call Graph & Compare, Route Callers, Code Divergence,
// Control/Data Flow, and Semantic Code Hints. Inactive tabs are
// lazy-loaded and issue zero requests.

import { lazy, Suspense, useMemo, useRef, type KeyboardEvent } from "react";
import { useSearchParams } from "react-router";

import { CodeGraphGraphPanel } from "./codeGraph/CodeGraphGraphPanel";
import {
  buildCodeGraphTabSearch,
  CODE_GRAPH_TABS,
  parseCodeGraphTab,
  type CodeGraphTabId,
} from "./codeGraph/codeGraphTabState";
import { symbolFromFinding } from "./CodeGraphPageSupport";
import { CodeGraphSelectors } from "./CodeGraphSelectors";
import "./codeGraph/codeGraphWorkbench.css";
import { useCodeGraphSelection } from "./useCodeGraphSelection";
import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";
import "../components/studio/studioPrimitives.css";
import type { ConsoleModel } from "../console/types";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";

const CodeGraphCallChainTab = lazy(() =>
  import("./codeGraph/CodeGraphCallChainTab").then((m) => ({
    default: m.CodeGraphCallChainTab,
  })),
);
const CodeGraphRouteCallersTab = lazy(() =>
  import("./codeGraph/CodeGraphRouteCallersTab").then((m) => ({
    default: m.CodeGraphRouteCallersTab,
  })),
);
const CodeGraphDivergenceTab = lazy(() =>
  import("./codeGraph/CodeGraphDivergenceTab").then((m) => ({
    default: m.CodeGraphDivergenceTab,
  })),
);
const CodeGraphFlowTab = lazy(() =>
  import("./codeGraph/CodeGraphFlowTab").then((m) => ({ default: m.CodeGraphFlowTab })),
);
const CodeGraphHintsTab = lazy(() =>
  import("./codeGraph/CodeGraphHintsTab").then((m) => ({ default: m.CodeGraphHintsTab })),
);

export function CodeGraphPage({
  model,
  client,
  repositories,
  repositoryCatalog,
}: {
  readonly model: ConsoleModel;
  readonly client?: EshuApiClient;
  readonly repositories?: readonly RepoListItem[];
  readonly repositoryCatalog?: RepositoryCatalogState;
}): React.JSX.Element {
  const candidates = useMemo(
    () => model.findings.filter((finding) => finding.type === "Dead code"),
    [model.findings],
  );
  const selection = useCodeGraphSelection({
    client,
    deadCandidates: candidates,
    model,
    repositories,
    repositoryCatalog,
  });
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = parseCodeGraphTab(searchParams.get("tab"));
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const selected = selection.selected;
  const selectableSymbols =
    selected &&
    !selection.symbols.some(
      (symbol) => (symbol.entityId ?? symbol.id) === (selected.entityId ?? selected.id),
    )
      ? [selected, ...selection.symbols]
      : selection.symbols;
  const repoId = selection.repository?.id ?? "";
  const defaultSymbol = selected ? symbolFromFinding(selected) : "";

  function selectTab(nextTab: CodeGraphTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildCodeGraphTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = CODE_GRAPH_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = CODE_GRAPH_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  return (
    <div className="page codegraph-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        badge={
          <Badge tone={repositoryCatalog?.kind === "unavailable" ? "warn" : "teal"}>
            {repositoryCatalog?.kind === "loading" && selection.repositories.length === 0
              ? "loading repositories…"
              : `${selection.repositories.length} indexed ${
                  selection.repositories.length === 1 ? "repository" : "repositories"
                }`}
          </Badge>
        }
        description="Trace symbol and module relationships, route callers, call chains, control flow, and divergence across repositories."
        eyebrow="Services · Code Graph"
        title="Code graph"
      />

      {repositoryCatalog?.kind === "unavailable" ? (
        <div className="studio-inline-alert" role="alert">
          <span>
            Repository catalog could not be loaded ({repositoryCatalog.error}). Retry to load
            indexed repositories.
          </span>
          {repositoryCatalog.retry !== undefined ? (
            <button className="btn ghost" onClick={repositoryCatalog.retry} type="button">
              Retry repositories
            </button>
          ) : null}
        </div>
      ) : null}

      <div className="studio-command-bar">
        <CodeGraphSelectors
          loading={selection.loading}
          onEntityChange={selection.selectEntity}
          onRepositoryChange={selection.selectRepository}
          repositories={selection.repositories}
          selectedEntityId={selected?.entityId ?? selected?.id ?? ""}
          selectedRepositoryId={selection.repository?.id ?? ""}
          symbols={selectableSymbols}
        />
      </div>

      <div aria-label="Code graph workbench" className="codegraph-tabs" role="tablist">
        {CODE_GRAPH_TABS.map((tab, index) => (
          <button
            aria-controls={`codegraph-panel-${tab.id}`}
            aria-selected={activeTab === tab.id}
            className={activeTab === tab.id ? "codegraph-tab active" : "codegraph-tab"}
            id={`codegraph-tab-${tab.id}`}
            key={tab.id}
            onClick={() => selectTab(tab.id)}
            onKeyDown={(event) => handleTabKeyDown(event, index)}
            ref={(node) => {
              tabRefs.current[tab.id] = node;
            }}
            role="tab"
            tabIndex={activeTab === tab.id ? 0 : -1}
            title={tab.description}
            type="button"
          >
            {tab.label}
          </button>
        ))}
      </div>

      {activeTab === "call-graph" ? (
        <div
          aria-labelledby="codegraph-tab-call-graph"
          className="codegraph-tab-body"
          id="codegraph-panel-call-graph"
          role="tabpanel"
        >
          <CodeGraphGraphPanel
            candidates={candidates}
            client={client}
            findingsProvenance={
              model.provenance.findings ?? (model.source === "demo" ? "demo" : "loading")
            }
            selection={selection}
          />
          <Suspense fallback={<PageLoading message="Loading call-chain tools." title="Loading" />}>
            <CodeGraphCallChainTab
              client={client}
              defaultStart={defaultSymbol}
              repoId={repoId}
              repositories={selection.repositories}
              symbols={selectableSymbols}
            />
          </Suspense>
        </div>
      ) : null}
      {activeTab === "route-callers" ? (
        <div
          aria-labelledby="codegraph-tab-route-callers"
          id="codegraph-panel-route-callers"
          role="tabpanel"
        >
          <Suspense fallback={<PageLoading message="Loading route callers." title="Loading" />}>
            <CodeGraphRouteCallersTab client={client} repoId={repoId} />
          </Suspense>
        </div>
      ) : null}
      {activeTab === "divergence" ? (
        <div
          aria-labelledby="codegraph-tab-divergence"
          id="codegraph-panel-divergence"
          role="tabpanel"
        >
          <Suspense fallback={<PageLoading message="Loading divergence." title="Loading" />}>
            <CodeGraphDivergenceTab client={client} repoId={repoId} />
          </Suspense>
        </div>
      ) : null}
      {activeTab === "flow" ? (
        <div aria-labelledby="codegraph-tab-flow" id="codegraph-panel-flow" role="tabpanel">
          <Suspense fallback={<PageLoading message="Loading code flow." title="Loading" />}>
            <CodeGraphFlowTab client={client} defaultSymbol={defaultSymbol} repoId={repoId} />
          </Suspense>
        </div>
      ) : null}
      {activeTab === "hints" ? (
        <div aria-labelledby="codegraph-tab-hints" id="codegraph-panel-hints" role="tabpanel">
          <Suspense fallback={<PageLoading message="Loading code hints." title="Loading" />}>
            <CodeGraphHintsTab
              client={client}
              entityId={selected?.entityId ?? ""}
              repoId={repoId}
              repoName={selection.repository?.name ?? ""}
              symbolName={defaultSymbol}
            />
          </Suspense>
        </div>
      ) : null}
    </div>
  );
}
