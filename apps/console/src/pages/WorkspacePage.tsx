import { useParams } from "react-router";

import { ServiceSpotlightPanel } from "./ServiceSpotlightPanel";
import { EshuApiClient } from "../api/client";
import type { FreshnessState, TruthLevel } from "../api/envelope";
import { loadWorkspaceStory } from "../api/repository";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import {
  StudioBentoStrip,
  StudioHeader,
  type StudioBentoTile,
  type StudioTone,
} from "../components/studio";
import { loadConsoleEnvironment } from "../config/environment";
import { EvidenceGrid } from "../grid/EvidenceGrid";
import { useAsyncResource } from "../hooks/useAsyncResource";
import { DeploymentGraphView } from "../visualization/DeploymentGraphView";

export function WorkspacePage(): React.JSX.Element {
  const { entityId, entityKind } = useParams();
  const validKind =
    entityKind === "repositories" || entityKind === "services" || entityKind === "workloads"
      ? entityKind
      : null;

  const storyRes = useAsyncResource(
    async () => {
      if (validKind === null) return null;
      const environment = loadConsoleEnvironment();
      const client =
        environment.mode === "private"
          ? new EshuApiClient({
              apiKey: environment.apiKey,
              baseUrl: environment.apiBaseUrl,
            })
          : undefined;
      return loadWorkspaceStory({
        client,
        entityId: entityId ?? "",
        entityKind: validKind,
        mode: environment.mode,
      });
    },
    [entityId, validKind],
    {
      enabled: validKind !== null,
      initialLoading: validKind !== null,
      resetDataOnReload: true,
      fallbackError: "Workspace unavailable",
    },
  );

  if (validKind !== null && storyRes.loading) {
    return <PageLoading title="Loading workspace" message="Loading live data." />;
  }

  const story = validKind !== null && !storyRes.error ? storyRes.data : null;
  if (story === null) {
    return (
      <section className="page-shell">
        <h1>Workspace unavailable</h1>
        <p>The selected entity is not available from the local Eshu API.</p>
      </section>
    );
  }
  const hasServiceDossier = story.serviceSpotlight !== undefined;
  const overviewTiles: readonly StudioBentoTile[] = story.overviewStats.map((stat, index) => ({
    id: `workspace-stat-${index}`,
    kicker: stat.label,
    value: stat.value,
    sub: stat.detail ?? "",
    tone: "neutral",
  }));

  return (
    <section className={`workspace-page${hasServiceDossier ? " service-workspace-page" : ""}`}>
      {!hasServiceDossier ? (
        <>
          <StudioHeader
            headingLevel={1}
            title={story.title}
            badge={<Badge tone="neutral">{story.kind}</Badge>}
            description={story.story}
            actions={
              <div className="workspace-truth-badges" role="group" aria-label="Truth and freshness">
                <Badge tone={truthBadgeTone(story.truth.level)}>{story.truth.level}</Badge>
                <Badge tone={freshnessBadgeTone(story.truth.freshness.state)}>
                  {story.truth.freshness.state}
                </Badge>
                <Badge tone="neutral">{story.truth.profile}</Badge>
              </div>
            }
          />
          {overviewTiles.length > 0 ? (
            <StudioBentoStrip ariaLabel="Workspace posture" tiles={overviewTiles} />
          ) : null}
        </>
      ) : null}

      <div className="workspace-grid">
        {hasServiceDossier ? <ServiceSpotlightPanel spotlight={story.serviceSpotlight} /> : null}
        <section className="workspace-panel-wide workspace-evidence-graph">
          <WorkspaceSectionHeading
            description={
              story.serviceSpotlight !== undefined
                ? "Structured proof behind the service story, with sources, artifacts, environments, and targets separated."
                : "Deployment relationships found from repository, workflow, and infrastructure evidence."
            }
            title="Deployment evidence map"
          />
          {story.deploymentGraph.nodes.length > 1 ? (
            <DeploymentGraphView detailTitle="Evidence index" graph={story.deploymentGraph} />
          ) : (
            <p className="inline-state">No deployment graph is available yet.</p>
          )}
        </section>
        <section className="workspace-panel-wide workspace-evidence-story">
          <WorkspaceSectionHeading
            description="Readable claims first, with the source and basis close enough to verify."
            title="Evidence story"
          />
          <EvidenceGrid rows={story.evidence} />
        </section>
        <div className="workspace-columns">
          <section className="workspace-support-panel">
            <WorkspaceSectionHeading
              description="Actionable cleanup, drift, or confidence issues for this entity."
              title="Findings"
            />
            {story.findings.length > 0 ? (
              <ul className="workspace-signal-list">
                {story.findings.map((finding) => (
                  <li key={finding}>{finding}</li>
                ))}
              </ul>
            ) : (
              <p className="inline-state">No findings reported for this entity.</p>
            )}
          </section>
          <section className="workspace-support-panel">
            <WorkspaceSectionHeading
              description="Known gaps, inferred edges, or coverage limits to keep in mind."
              title="Known gaps"
            />
            {story.limitations.length > 0 ? (
              <ul className="workspace-signal-list">
                {story.limitations.map((limitation) => (
                  <li key={limitation}>{limitation}</li>
                ))}
              </ul>
            ) : (
              <p className="inline-state">No known gaps reported for this entity.</p>
            )}
          </section>
        </div>
      </div>
    </section>
  );
}

function truthBadgeTone(level: TruthLevel): StudioTone {
  if (level === "exact") return "teal";
  if (level === "derived") return "violet";
  return "ember";
}

function freshnessBadgeTone(state: FreshnessState): StudioTone {
  if (state === "fresh") return "teal";
  if (state === "building") return "violet";
  if (state === "stale") return "ember";
  return "neutral";
}

function WorkspaceSectionHeading({
  description,
  title,
}: {
  readonly description: string;
  readonly title: string;
}): React.JSX.Element {
  return (
    <div className="workspace-section-heading">
      <h2>{title}</h2>
      <p>{description}</p>
    </div>
  );
}
