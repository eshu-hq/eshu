// appRoutes.tsx — extracted route table for App.tsx.
// Keeps App.tsx under 500 lines by housing the full <Routes> declaration here.
import { lazy, Suspense } from "react";
import { Route, Routes } from "react-router";

import type { BrowserSessionAuth, EshuApiClient } from "./api/client";
import { demoDefaults } from "./api/demoClient";
import type { RepoListItem } from "./api/repoCatalog";
import { APP_ROUTE_PATHS } from "./appRoutePaths";
import { AdminRouteGuard } from "./auth/AdminRouteGuard";
import { PageLoading } from "./components/PageLoading";
import type { SourceState } from "./components/SourceControls";
import type { ConsoleModel } from "./console/types";
import { AdminPage } from "./pages/AdminPage";
import { AskPage } from "./pages/AskPage";
import { CapabilityMatrixPage } from "./pages/CapabilityMatrixPage";
import { ChangedSincePage } from "./pages/ChangedSincePage";
import { CICDRunCorrelationsPage } from "./pages/CICDRunCorrelationsPage";
import { CloudDriftPage } from "./pages/CloudDriftPage";
import { CloudPage } from "./pages/CloudPage";
import { CollectorReadinessPage } from "./pages/CollectorReadinessPage";
import { DashboardPage } from "./pages/DashboardPage";
import { DependenciesPage } from "./pages/DependenciesPage";
import { FreshnessCausalityPage } from "./pages/FreshnessCausalityPage";
import { IacPage } from "./pages/IacPage";
import { ImagesPage } from "./pages/ImagesPage";
import { IncidentContextPage } from "./pages/IncidentContextPage";
import { NodesPage } from "./pages/NodesPage";
import { ObservabilityPage } from "./pages/ObservabilityPage";
import { OperationsPage } from "./pages/OperationsPage";
import { RelationshipsPage } from "./pages/RelationshipsPage";
import { ReplatformingPage } from "./pages/ReplatformingPage";
import { RepositoriesPage } from "./pages/RepositoriesPage";
import { RepoSourcePage } from "./pages/RepoSourcePage";
import { SecretsIamPage } from "./pages/SecretsIamPage";
import { StatusPage } from "./pages/StatusPage";
import { SurfaceInventoryPage } from "./pages/SurfaceInventoryPage";
import { TopologyPage } from "./pages/TopologyPage";
import { VulnDetailPage } from "./pages/VulnDetailPage";
import type { RepositoryCatalogState } from "./repositoryCatalogLifecycle";

// WorkspacePage is code-split via React.lazy (issue #3331), so this route has an
// extra dynamic-import hop before its content renders. See App.tsx for details.
const WorkspacePage = lazy(() =>
  import("./pages/WorkspacePage").then((module) => ({ default: module.WorkspacePage })),
);

// SemanticSearchPage is code-split via React.lazy (issue #4024) so its
// search surface stays out of the eagerly loaded main bundle.
const ContentSearchPage = lazy(() =>
  import("./pages/ContentSearchPage").then((module) => ({ default: module.ContentSearchPage })),
);

const SemanticSearchPage = lazy(() =>
  import("./pages/SemanticSearchPage").then((module) => ({
    default: module.SemanticSearchPage,
  })),
);

const SbomPage = lazy(() =>
  import("./pages/SbomPage").then((module) => ({ default: module.SbomPage })),
);

const FindingsPage = lazy(() =>
  import("./pages/FindingsPage").then((module) => ({ default: module.FindingsPage })),
);

const ServiceEvidenceGraphPage = lazy(() =>
  import("./pages/ServiceEvidenceGraphPage").then((module) => ({
    default: module.ServiceEvidenceGraphPage,
  })),
);

const ExposurePathPage = lazy(() =>
  import("./pages/ExposurePathPage").then((m) => ({ default: m.ExposurePathPage })),
);
const CatalogPage = lazy(() =>
  import("./pages/CatalogPage").then((m) => ({ default: m.CatalogPage })),
);

const DeadCodePage = lazy(() =>
  import("./pages/DeadCodePage").then((module) => ({ default: module.DeadCodePage })),
);

// GuidedQuestionsPage is code-split via React.lazy (issue #4746) so its
// query-playbooks live surface stays out of the eagerly loaded main bundle.
const GuidedQuestionsPage = lazy(() =>
  import("./pages/GuidedQuestionsPage").then((module) => ({
    default: module.GuidedQuestionsPage,
  })),
);

const CodeGraphPage = lazy(() =>
  import("./pages/CodeGraphPage").then((module) => ({ default: module.CodeGraphPage })),
);

// Graph Explorer owns its deployment-story mapper and inspector. Keep that
// route-specific graph surface out of the eager console shell.
const ExplorerPage = lazy(() =>
  import("./pages/ExplorerPage").then((module) => ({ default: module.ExplorerPage })),
);

// VulnerabilitiesPage owns the advisory catalog, its bounded filter client,
// and the reachable-vulnerability view. Keep that route-specific surface out
// of the eager console shell while preserving an honest loading state.
const VulnerabilitiesPage = lazy(() =>
  import("./pages/VulnerabilitiesPage").then((module) => ({
    default: module.VulnerabilitiesPage,
  })),
);

// ProfilePage is code-split via React.lazy (issue #5164): its self-service
// API-token create/rotate/revoke controls and reveal-once panel pushed the
// eagerly loaded main chunk over the console-bundle-budget threshold, and
// the profile surface is not needed on initial app load for most routes.
const ProfilePage = lazy(() =>
  import("./pages/ProfilePage").then((module) => ({ default: module.ProfilePage })),
);

// ImpactPage owns the deployment graph mapper, structured trace evidence, and
// graph presentation. Keep that route-specific surface out of the eager shell.
const ImpactPage = lazy(() =>
  import("./pages/ImpactPage").then((module) => ({ default: module.ImpactPage })),
);

// KnowledgeHomePage is the "/" front door. Lazy so its panels and styles stay
// out of the eagerly loaded shell bundle.
const KnowledgeHomePage = lazy(() =>
  import("./pages/home/KnowledgeHomePage").then((module) => ({
    default: module.KnowledgeHomePage,
  })),
);

// SecurityCommandPage houses the unified six-view /security workspace. Keep it
// code-split via React.lazy so it adds zero bytes to the eager main bundle.
const SecurityCommandPage = lazy(() =>
  import("./pages/security/SecurityCommandPage").then((module) => ({
    default: module.SecurityCommandPage,
  })),
);

// ServiceReportPage owns the 3-tab workbench. Lazy so it stays out of the eager bundle.
const ServiceReportPage = lazy(() =>
  import("./pages/ServiceReportPage").then((m) => ({ default: m.ServiceReportPage })),
);

export interface AppRoutesProps {
  readonly model: ConsoleModel;
  readonly client: EshuApiClient | undefined;
  readonly source: SourceState;
  readonly repositories: readonly RepoListItem[];
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly onOpenService: (name: string) => void;
  // onFind runs the shell's entity search (repo → service → CVE → explorer).
  // Home's search box uses it so both boxes resolve names the same way.
  readonly onFind?: (query: string) => void;
  // auth gates /admin (issue #4969): the route guard and AdminPage's
  // per-panel gating both derive from this session auth. Undefined in tests
  // that don't exercise gating — fails open, matching capabilityAccess.ts.
  readonly auth?: BrowserSessionAuth | null;
}

// AppRoutes renders the full route table for the connected console shell.
// Only rendered when source.status === "connected".
export function AppRoutes({
  model,
  client,
  source,
  repositories,
  repositoryCatalog,
  auth,
  onOpenService,
  onFind,
}: AppRoutesProps): React.JSX.Element {
  const sourceLabel = source.mode === "demo" ? "demo fixtures" : "live";
  const cloudDriftDemoDefaults = source.mode === "demo" ? demoDefaults.cloudDrift : undefined;

  return (
    <Routes>
      <Route
        path={APP_ROUTE_PATHS.root}
        element={
          <Suspense fallback={<span data-page-loading="" hidden />}>
            <KnowledgeHomePage
              client={client}
              onFind={onFind ?? ((query) => onOpenService(query))}
            />
          </Suspense>
        }
      />
      <Route path={APP_ROUTE_PATHS.status} element={<StatusPage client={client} />} />
      <Route
        path={APP_ROUTE_PATHS.dashboard}
        element={
          <DashboardPage
            model={model}
            client={client}
            onOpenService={onOpenService}
            repositories={repositories}
            repositoryCatalog={repositoryCatalog}
          />
        }
      />
      <Route path={APP_ROUTE_PATHS.ask} element={<AskPage source={source} />} />
      <Route
        path={APP_ROUTE_PATHS.semanticSearch}
        element={
          <Suspense
            fallback={<PageLoading title="Loading semantic search" message="Loading live data." />}
          >
            <SemanticSearchPage client={client} repositoryCatalog={repositoryCatalog} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.contentSearch}
        element={
          <Suspense fallback={<PageLoading title="Loading file content search" />}>
            <ContentSearchPage client={client} repositoryCatalog={repositoryCatalog} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.guidedQuestions}
        element={
          <Suspense
            fallback={<PageLoading title="Loading guided questions" message="Loading live data." />}
          >
            <GuidedQuestionsPage client={client} source={source} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.impact}
        element={
          <Suspense fallback={<PageLoading title="Loading impact" message="Loading live data." />}>
            <ImpactPage model={model} client={client} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.exposure}
        element={
          <Suspense
            fallback={
              <PageLoading title="Loading exposure workbench" message="Loading live data." />
            }
          >
            <ExposurePathPage
              catalogTruncated={model.serviceCatalogSummary?.truncated}
              client={client}
              services={model.services}
            />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.changedSince}
        element={<ChangedSincePage client={client} repositories={repositories} />}
      />
      <Route
        path={APP_ROUTE_PATHS.explorer}
        element={
          <Suspense
            fallback={
              <PageLoading title="Loading Graph Explorer" message="Loading graph evidence." />
            }
          >
            <ExplorerPage model={model} client={client} onOpenService={onOpenService} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.relationships}
        element={<RelationshipsPage model={model} client={client} />}
      />
      <Route
        path={APP_ROUTE_PATHS.serviceStory}
        element={
          <Suspense
            fallback={<PageLoading title="Loading service story" message="Loading live data." />}
          >
            <ServiceEvidenceGraphPage model={model} client={client} onOpenService={onOpenService} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.serviceStoryDetail}
        element={
          <Suspense
            fallback={<PageLoading title="Loading service story" message="Loading live data." />}
          >
            <ServiceEvidenceGraphPage model={model} client={client} onOpenService={onOpenService} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.serviceReport}
        element={
          <Suspense fallback={<PageLoading title="Loading service report" />}>
            <ServiceReportPage model={model} client={client} onOpenService={onOpenService} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.serviceReportDetail}
        element={
          <Suspense fallback={<PageLoading title="Loading service report" />}>
            <ServiceReportPage model={model} client={client} onOpenService={onOpenService} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.nodes}
        element={<NodesPage client={client} sourceLabel={sourceLabel} />}
      />
      <Route
        path={APP_ROUTE_PATHS.codeGraph}
        element={
          <Suspense
            fallback={
              <PageLoading
                title="Loading Code Graph"
                message="Loading repository-scoped graph controls."
              />
            }
          >
            <CodeGraphPage
              model={model}
              client={client}
              repositories={repositories}
              repositoryCatalog={repositoryCatalog}
            />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.repositories}
        element={
          <RepositoriesPage
            client={client}
            model={model}
            repositoryCatalog={repositoryCatalog}
            onOpenService={onOpenService}
          />
        }
      />
      <Route path={APP_ROUTE_PATHS.repositorySource} element={<RepoSourcePage client={client} />} />
      <Route
        path={APP_ROUTE_PATHS.cloud}
        element={<CloudPage client={client} sourceLabel={sourceLabel} />}
      />
      <Route
        path={APP_ROUTE_PATHS.ciCdRunCorrelations}
        element={<CICDRunCorrelationsPage client={client} model={model} />}
      />
      <Route
        path={APP_ROUTE_PATHS.cloudDrift}
        element={<CloudDriftPage client={client} demoDefaults={cloudDriftDemoDefaults} />}
      />
      <Route
        path={APP_ROUTE_PATHS.secretsIam}
        element={<SecretsIamPage model={model} client={client} />}
      />
      <Route
        path={APP_ROUTE_PATHS.topology}
        element={<TopologyPage client={client} model={model} onOpenService={onOpenService} />}
      />
      <Route
        path={APP_ROUTE_PATHS.incidents}
        element={
          <IncidentContextPage model={model} client={client} onOpenService={onOpenService} />
        }
      />
      <Route
        path={APP_ROUTE_PATHS.incidentContext}
        element={
          <IncidentContextPage model={model} client={client} onOpenService={onOpenService} />
        }
      />
      <Route
        path={APP_ROUTE_PATHS.catalog}
        element={
          <Suspense fallback={<PageLoading title="Loading catalog workbench" />}>
            <CatalogPage
              client={client}
              model={model}
              onOpenService={onOpenService}
              repositories={repositories}
            />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.images}
        element={<ImagesPage client={client} sourceLabel={sourceLabel} />}
      />
      <Route
        path={APP_ROUTE_PATHS.capabilities}
        element={<CapabilityMatrixPage client={client} sourceLabel={sourceLabel} />}
      />
      <Route
        path={APP_ROUTE_PATHS.surfaceInventory}
        element={<SurfaceInventoryPage client={client} sourceLabel={sourceLabel} />}
      />
      <Route
        path={APP_ROUTE_PATHS.iac}
        element={<IacPage model={model} client={client} sourceLabel={sourceLabel} />}
      />
      <Route
        path={APP_ROUTE_PATHS.replatforming}
        element={<ReplatformingPage model={model} client={client} />}
      />
      <Route
        path={APP_ROUTE_PATHS.security}
        element={
          <Suspense
            fallback={
              <PageLoading
                title="Loading Security Command"
                message="Loading live security posture."
              />
            }
          >
            <SecurityCommandPage client={client} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.findings}
        element={
          <Suspense fallback={<PageLoading title="Loading findings workbench" />}>
            <FindingsPage client={client} model={model} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.deadCode}
        element={
          <Suspense
            fallback={
              <PageLoading title="Loading dead-code workbench" message="Loading live data." />
            }
          >
            <DeadCodePage client={client} model={model} repositoryCatalog={repositoryCatalog} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.vulnerabilities}
        element={
          <Suspense
            fallback={
              <PageLoading
                title="Loading vulnerabilities"
                message="Loading vulnerability intelligence."
                className="page narrow"
                aria-live="polite"
              />
            }
          >
            <VulnerabilitiesPage model={model} client={client} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.vulnerabilityDetail}
        element={<VulnDetailPage model={model} client={client} />}
      />
      <Route
        path={APP_ROUTE_PATHS.sbom}
        element={
          <Suspense fallback={<PageLoading title="Loading SBOM workbench" />}>
            <SbomPage client={client} sourceLabel={sourceLabel} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.dependencies}
        element={<DependenciesPage client={client} sourceLabel={sourceLabel} />}
      />
      <Route path={APP_ROUTE_PATHS.observability} element={<ObservabilityPage client={client} />} />
      <Route
        path={APP_ROUTE_PATHS.collectorReadiness}
        element={
          <CollectorReadinessPage
            rows={model.collectorReadiness}
            provenance={model.provenance.collectorReadiness ?? "empty"}
          />
        }
      />
      <Route
        path={APP_ROUTE_PATHS.operations}
        element={<OperationsPage model={model} client={client} />}
      />
      <Route
        path={APP_ROUTE_PATHS.freshnessCausality}
        element={<FreshnessCausalityPage client={client} />}
      />
      <Route
        path={APP_ROUTE_PATHS.profile}
        element={
          <Suspense fallback={<PageLoading title="Profile" message="Loading profile…" />}>
            <ProfilePage client={client} />
          </Suspense>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.admin}
        element={
          <AdminRouteGuard auth={auth}>
            <AdminPage client={client} baseUrl={source.base} auth={auth} />
          </AdminRouteGuard>
        }
      />
      <Route
        path={APP_ROUTE_PATHS.workspace}
        element={
          <Suspense
            fallback={<PageLoading title="Loading workspace" message="Loading live data." />}
          >
            <WorkspacePage />
          </Suspense>
        }
      />
    </Routes>
  );
}
