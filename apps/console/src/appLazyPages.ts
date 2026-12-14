// appLazyPages.ts — code-split (React.lazy) route pages for appRoutes.tsx.
// Split out of appRoutes.tsx (#12804) so the route table stays under the
// file-size cap; every page here ships in its own chunk, out of the eagerly
// loaded console shell (scripts/console-bundle-budget.mjs).
import { lazy } from "react";

// WorkspacePage is code-split via React.lazy (issue #3331), so this route has an
// extra dynamic-import hop before its content renders. See App.tsx for details.
export const WorkspacePage = lazy(() =>
  import("./pages/WorkspacePage").then((module) => ({ default: module.WorkspacePage })),
);

// SemanticSearchPage is code-split via React.lazy (issue #4024) so its
// search surface stays out of the eagerly loaded main bundle.
export const ContentSearchPage = lazy(() =>
  import("./pages/ContentSearchPage").then((module) => ({ default: module.ContentSearchPage })),
);

export const SemanticSearchPage = lazy(() =>
  import("./pages/SemanticSearchPage").then((module) => ({
    default: module.SemanticSearchPage,
  })),
);

export const SbomPage = lazy(() =>
  import("./pages/SbomPage").then((module) => ({ default: module.SbomPage })),
);

export const FindingsPage = lazy(() =>
  import("./pages/FindingsPage").then((module) => ({ default: module.FindingsPage })),
);

export const ExposurePathPage = lazy(() =>
  import("./pages/ExposurePathPage").then((module) => ({ default: module.ExposurePathPage })),
);

export const CatalogPage = lazy(() =>
  import("./pages/CatalogPage").then((module) => ({ default: module.CatalogPage })),
);

export const DeadCodePage = lazy(() =>
  import("./pages/DeadCodePage").then((module) => ({ default: module.DeadCodePage })),
);

// ReplatformingPage is code-split (#12820): its 3-tab workbench and the
// per-tab plan/ownership chunks stay out of the eagerly loaded console shell.
export const ReplatformingPage = lazy(() =>
  import("./pages/ReplatformingPage").then((module) => ({ default: module.ReplatformingPage })),
);

// GuidedQuestionsPage is code-split via React.lazy (issue #4746) so its
// query-playbooks live surface stays out of the eagerly loaded main bundle.
export const GuidedQuestionsPage = lazy(() =>
  import("./pages/GuidedQuestionsPage").then((module) => ({
    default: module.GuidedQuestionsPage,
  })),
);

export const CodeGraphPage = lazy(() =>
  import("./pages/CodeGraphPage").then((module) => ({ default: module.CodeGraphPage })),
);

// Graph Explorer owns its deployment-story mapper and inspector. Keep that
// route-specific graph surface out of the eager console shell.
export const ExplorerPage = lazy(() =>
  import("./pages/ExplorerPage").then((module) => ({ default: module.ExplorerPage })),
);

// VulnerabilitiesPage owns the advisory catalog, its bounded filter client,
// and the reachable-vulnerability view. Keep that route-specific surface out
// of the eager console shell while preserving an honest loading state.
export const VulnerabilitiesPage = lazy(() =>
  import("./pages/VulnerabilitiesPage").then((module) => ({
    default: module.VulnerabilitiesPage,
  })),
);

// ProfilePage is code-split via React.lazy (issue #5164): its self-service
// API-token create/rotate/revoke controls and reveal-once panel pushed the
// eagerly loaded main chunk over the console-bundle-budget threshold, and
// the profile surface is not needed on initial app load for most routes.
export const ProfilePage = lazy(() =>
  import("./pages/ProfilePage").then((module) => ({ default: module.ProfilePage })),
);

// ImpactPage owns the deployment graph mapper, structured trace evidence, and
// graph presentation. Keep that route-specific surface out of the eager shell.
export const ImpactPage = lazy(() =>
  import("./pages/ImpactPage").then((module) => ({ default: module.ImpactPage })),
);

// KnowledgeHomePage is the "/" front door. Lazy so its panels and styles stay
// out of the eagerly loaded shell bundle.
export const KnowledgeHomePage = lazy(() =>
  import("./pages/home/KnowledgeHomePage").then((module) => ({
    default: module.KnowledgeHomePage,
  })),
);

// SecurityCommandPage houses the unified six-view /security workspace. Keep it
// code-split via React.lazy so it adds zero bytes to the eager main bundle.
export const SecurityCommandPage = lazy(() =>
  import("./pages/security/SecurityCommandPage").then((module) => ({
    default: module.SecurityCommandPage,
  })),
);

// ServiceReportPage owns the 3-tab workbench. Lazy so it stays out of the eager bundle.
export const ServiceReportPage = lazy(() =>
  import("./pages/ServiceReportPage").then((module) => ({ default: module.ServiceReportPage })),
);

export const ServiceEvidenceGraphPage = lazy(() =>
  import("./pages/ServiceEvidenceGraphPage").then((module) => ({
    default: module.ServiceEvidenceGraphPage,
  })),
);

// RepositoriesPage and RepoSourcePage are code-split (#12804): the
// repositories workbench (directory, language inventory, manifest
// dependencies, inspector) and the source browser stay out of the eager shell.
export const RepositoriesPage = lazy(() =>
  import("./pages/RepositoriesPage").then((module) => ({ default: module.RepositoriesPage })),
);

export const RepoSourcePage = lazy(() =>
  import("./pages/RepoSourcePage").then((module) => ({ default: module.RepoSourcePage })),
);

// RelationshipsPage owns the 2-tab typed-edge catalog & paginated edges
// workbench (#12817). Keep it code-split out of the eager console shell.
export const RelationshipsPage = lazy(() =>
  import("./pages/RelationshipsPage").then((module) => ({
    default: module.RelationshipsPage,
  })),
);

// TopologyPage owns the 4-tab code-to-cloud topology workbench (#12819).
export const TopologyPage = lazy(() =>
  import("./pages/TopologyPage").then((module) => ({ default: module.TopologyPage })),
);

// ChangedSincePage owns the 3-tab freshness workbench (#12821): generation
// delta, service lineage changes, and packet comparison stay out of the eager shell.
export const ChangedSincePage = lazy(() =>
  import("./pages/ChangedSincePage").then((module) => ({ default: module.ChangedSincePage })),
);

// NodesPage is code-split (#12818): the graph entity inventory, the node
// context inspector, and their workbench styles stay out of the eager shell.
export const NodesPage = lazy(() =>
  import("./pages/NodesPage").then((module) => ({ default: module.NodesPage })),
);
