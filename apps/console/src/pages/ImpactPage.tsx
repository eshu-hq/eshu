// pages/ImpactPage.tsx
// Impact workbench shell (#12722). The URL owns the impact query, the
// deployable-unit packet query, and the evidence tab; this shell derives the
// review input from the URL, loads it through useImpactReviewLifecycle, and
// composes the query bar, graph panel (with mode switching), entity inspector,
// and lazy evidence tabs from pages/impact/. No state is mirrored from the URL
// through effects: drafts reset by remounting on the query key.
import { useMemo, useState } from "react";
import { useSearchParams } from "react-router";

import { ImpactEntityInspector } from "./impact/ImpactEntityInspector";
import { impactEntityIndex, type ImpactEntityFacts } from "./impact/impactEntityPivots";
import { ImpactEvidenceTabs } from "./impact/ImpactEvidenceTabs";
import { ImpactGraphPanel } from "./impact/ImpactGraphPanel";
import { ImpactQueryBar } from "./impact/ImpactQueryBar";
import {
  activeImpactTab,
  impactQueryFromSearch,
  impactQueryKey,
  impactReviewInput,
  impactSearchWithPacket,
  impactSearchWithQuery,
  impactSearchWithTab,
  packetQueryFromSearch,
  type ImpactQuery,
  type PacketQuery,
} from "./impact/impactQueryState";
import { impactStats } from "./impact/impactStats";
import { useImpactGraphWorkbench } from "./impact/useImpactGraphWorkbench";
import { useImpactReviewLifecycle } from "./useImpactReviewLifecycle";
import type { EshuApiClient } from "../api/client";
import { demoDefaults } from "../api/demoClient";
import { Badge } from "../components/atoms";
import { StudioBentoStrip, StudioHeader } from "../components/studio";
import { defaultServiceName } from "../console/defaultEntity";
import type { ConsoleModel } from "../console/types";
import "./impactPage.css";

export function ImpactPage({
  client,
  model,
}: {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const demoMode = model.source === "demo";
  const canLoad = (model.source === "live" || demoMode) && client !== undefined;
  // Auto-load a sensible default on open: in live mode with no explicit target,
  // seed a real service from the catalog so the page renders a graph at once.
  const liveDefaultTarget = demoMode ? "" : defaultServiceName(model);

  const query = impactQueryFromSearch(searchParams, {
    environment: demoMode ? demoDefaults.impact.environment : "",
    kind: demoMode ? demoDefaults.impact.kind : null,
    target: demoMode ? demoDefaults.impact.target : liveDefaultTarget,
  });
  const queryKey = impactQueryKey(query);
  // The lifecycle keys its request on the review-affecting fields only, so tab
  // or packet URL changes never refetch the review or reset the selection.
  const reviewInput = impactReviewInput(query);
  const packetQuery = packetQueryFromSearch(searchParams);
  const tab = activeImpactTab(searchParams);

  const [reload, setReload] = useState(0);
  const lifecycle = useImpactReviewLifecycle(canLoad ? client : undefined, reviewInput, reload);
  const { busy, error, review } = lifecycle;
  const workbench = useImpactGraphWorkbench(review, lifecycle.selectedNode, lifecycle.selectNode);
  const facts = useMemo(
    () => (review === null ? new Map<string, ImpactEntityFacts>() : impactEntityIndex(review)),
    [review],
  );
  const stats = impactStats(review, workbench.graph);

  const submitQuery = (next: ImpactQuery): void => {
    setSearchParams(impactSearchWithQuery(searchParams, next));
    setReload((count) => count + 1);
  };
  const submitPacket = (next: PacketQuery): void => {
    setSearchParams(impactSearchWithPacket(searchParams, next));
  };

  return (
    <div className="page impact-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        badge={
          <Badge tone={canLoad ? "teal" : "warn"}>
            {canLoad ? (demoMode ? "demo fixtures" : "live API") : "connect live API"}
          </Badge>
        }
        description="Trace upstream callers, downstream blast radius, and deployment chains for any service or repository."
        eyebrow="Graph · Blast Radius & Impact"
        title="Impact"
      />

      <ImpactQueryBar
        busy={busy}
        canLoad={canLoad}
        initial={query}
        key={queryKey}
        model={model}
        onSubmit={submitQuery}
      />

      {!canLoad ? (
        <p className="inline-state">
          {demoMode ? "Demo fixture client unavailable." : "Live Eshu API connection unavailable."}
        </p>
      ) : null}
      {error ? <p className="src-err">{error}</p> : null}

      <div className="mt">
        <StudioBentoStrip ariaLabel="Impact analysis posture" tiles={stats} />
      </div>

      <div className="impact-layout mt">
        <ImpactGraphPanel busy={busy} review={review} workbench={workbench} />
        <ImpactEntityInspector
          edges={workbench.graph.edges}
          facts={facts}
          nodes={workbench.graph.nodes}
          onSelectNode={workbench.selectNodeById}
          search={searchParams}
          selectedNode={workbench.selectedNode}
        />
      </div>

      <ImpactEvidenceTabs
        evidence={{
          canInspectEntity: workbench.canInspectEntity,
          onInspectEntity: workbench.inspectEntity,
          review,
          search: searchParams,
        }}
        onSelectTab={(next) => setSearchParams(impactSearchWithTab(searchParams, next))}
        packet={{
          canLoad,
          client,
          onSubmit: submitPacket,
          query: packetQuery,
        }}
        tab={tab}
      />
    </div>
  );
}
