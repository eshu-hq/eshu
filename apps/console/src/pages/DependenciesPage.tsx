// pages/DependenciesPage.tsx
// Dependency workbench shell: three tabs over one route, synced to the URL so
// every view is linkable. Repository Graph (default) is the cross-repo graph;
// Package Dependencies (?tab=packages) browses the package inventory; Package
// Chains (?tab=chains, or any ?repo=) shows package-evidenced repo chains.
// The tab is derived from the URL, never mirrored into state, and each panel
// is lazy-loaded so its code stays out of the eager main bundle.
import { lazy, Suspense, useRef } from "react";
import { useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import { Badge } from "../components/atoms";
import { StudioHeader } from "../components/studio";
import "../components/studio/studioPrimitives.css";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import "./dependencies/dependencies.css";

const EcosystemDependencyPanel = lazy(() => import("./dependencies/EcosystemDependencyPanel"));
const PackageDependencyBrowser = lazy(() => import("./dependencies/PackageDependencyBrowser"));
const RepoDependencyChains = lazy(() => import("./dependencies/RepoDependencyChains"));

type Tab = "graph" | "packages" | "chains";

const TABS: ReadonlyArray<{ readonly id: Tab; readonly label: string }> = [
  { id: "graph", label: "Repository Graph" },
  { id: "packages", label: "Package Dependencies" },
  { id: "chains", label: "Package Chains" },
];

// activeTab derives the tab from the URL: a repo anchor always means chains.
export function activeTab(params: URLSearchParams): Tab {
  if ((params.get("repo")?.trim() ?? "") !== "") return "chains";
  const tab = params.get("tab");
  return tab === "packages" || tab === "chains" ? tab : "graph";
}

export function DependenciesPage({
  client,
  repositoryCatalog,
  sourceLabel = "live",
}: {
  readonly client?: EshuApiClient;
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = activeTab(searchParams);
  const repo = searchParams.get("repo")?.trim() ?? "";
  const tabRefs = useRef<Partial<Record<Tab, HTMLButtonElement | null>>>({});

  // Graph and packages drop any repo anchor; chains keeps the current one.
  const selectTab = (next: Tab, focus = false): void => {
    if (next !== tab) {
      if (next === "graph") setSearchParams({});
      else if (next === "packages") setSearchParams({ tab: "packages" });
      else setSearchParams(repo !== "" ? { tab: "chains", repo } : { tab: "chains" });
    }
    if (focus) tabRefs.current[next]?.focus();
  };

  const openChains = (repository: string): void => {
    setSearchParams({ tab: "chains", repo: repository });
  };

  const onTabKey = (event: React.KeyboardEvent<HTMLButtonElement>): void => {
    const index = TABS.findIndex((entry) => entry.id === tab);
    const target =
      event.key === "ArrowRight"
        ? TABS[(index + 1) % TABS.length]
        : event.key === "ArrowLeft"
          ? TABS[(index - 1 + TABS.length) % TABS.length]
          : event.key === "Home"
            ? TABS[0]
            : event.key === "End"
              ? TABS[TABS.length - 1]
              : null;
    if (target === null) return;
    event.preventDefault();
    selectTab(target.id, true);
  };

  const indexedRepos = repositoryCatalog?.repositories.length ?? 0;

  return (
    <div className="page">
      <StudioHeader
        badge={
          <Badge tone="teal">
            {indexedRepos > 0
              ? `${indexedRepos} indexed ${indexedRepos === 1 ? "repository" : "repositories"}`
              : sourceLabel}
          </Badge>
        }
        description="See which repositories depend on each other, browse package dependencies in either direction, and trace consumed packages back to likely publisher repositories."
        eyebrow="Services · Dependencies"
        title="Dependencies"
      />
      <div className="seg dep-tabs" role="tablist" aria-label="Dependency views">
        {TABS.map((entry) => (
          <button
            key={entry.id}
            ref={(node) => {
              tabRefs.current[entry.id] = node;
            }}
            type="button"
            id={`dependencies-tab-${entry.id}`}
            role="tab"
            aria-selected={tab === entry.id}
            aria-controls={tab === entry.id ? `dependencies-panel-${entry.id}` : undefined}
            className={tab === entry.id ? "active" : ""}
            tabIndex={tab === entry.id ? 0 : -1}
            onClick={() => selectTab(entry.id)}
            onKeyDown={onTabKey}
          >
            {entry.label}
          </button>
        ))}
      </div>
      <div
        id={`dependencies-panel-${tab}`}
        role="tabpanel"
        aria-labelledby={`dependencies-tab-${tab}`}
      >
        <Suspense
          fallback={
            <div className="conn-state compact" role="status">
              <div className="conn-spinner" aria-hidden />
              <p>Loading view…</p>
            </div>
          }
        >
          {tab === "graph" ? (
            <EcosystemDependencyPanel
              client={client}
              sourceLabel={sourceLabel}
              onOpenChains={openChains}
            />
          ) : tab === "packages" ? (
            <PackageDependencyBrowser client={client} sourceLabel={sourceLabel} />
          ) : (
            <RepoDependencyChains
              key={repo}
              client={client}
              repository={repo}
              repositoryCatalog={repositoryCatalog}
              onRepositoryChange={openChains}
              sourceLabel={sourceLabel}
            />
          )}
        </Suspense>
      </div>
    </div>
  );
}
