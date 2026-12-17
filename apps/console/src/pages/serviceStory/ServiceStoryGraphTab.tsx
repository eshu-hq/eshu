// pages/serviceStory/ServiceStoryGraphTab.tsx
// Tab 1 (Story & Evidence Graph): zero-useEffect loader over
// GET /api/v0/services/{name}/story + POST /api/v0/visualizations/derive (#12802).

import { useState } from "react";

import {
  ErrorBar,
  limitsLine,
  LoadingState,
  NextCalls,
  NodeTypeLegend,
  StateList,
  TruncationNotice,
  TruthLine,
  uniqueNodeTypes,
} from "./ServiceStoryParts";
import { useServiceStoryResource } from "./useServiceStoryResource";
import type { EshuApiClient } from "../../api/client";
import type { ServiceEvidenceGraphResult } from "../../api/serviceEvidenceGraph";
import { Panel } from "../../components/atoms";
import type { EvidenceSelection } from "../../components/EvidenceDrawer";
import { EvidencePanel } from "../../components/EvidencePanel";
import { GraphCanvas } from "../../components/GraphCanvas";
import { ServiceStoryRelationshipList } from "../../components/ServiceStoryRelationshipList";
import {
  parseAmbiguousServiceError,
  StudioAmbiguousPicker,
  type AmbiguousServiceCandidate,
} from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { visualizationEvidencePanelData } from "../../components/visualizationEvidencePanel";

type Packet = NonNullable<ServiceEvidenceGraphResult["packet"]>;

export interface ServiceStoryGraphTabProps {
  readonly client?: EshuApiClient;
  readonly onOpenService?: (name: string) => void;
  readonly onRetry: () => void;
  readonly onSelectCandidate?: (candidate: AmbiguousServiceCandidate) => void;
  readonly reloadNonce: number;
  readonly serviceId?: string;
  readonly serviceName: string;
}

export function ServiceStoryGraphTab({
  client,
  onOpenService,
  onRetry,
  onSelectCandidate,
  reloadNonce,
  serviceId,
  serviceName,
}: ServiceStoryGraphTabProps): React.JSX.Element {
  const [selected, setSelected] = useState<EvidenceSelection | null>(null);
  const res = useServiceStoryResource(client, serviceName, reloadNonce, serviceId);
  const result = res.data;

  return (
    <div className="seg-tab-body" data-testid="service-story-graph-tab">
      {res.error !== null ? <ErrorBar onRetry={onRetry}>{res.error}</ErrorBar> : null}
      {res.loading && result === null ? <LoadingState message="Loading service story…" /> : null}
      {result !== null ? (
        <ServiceEvidenceResult
          onOpenService={onOpenService}
          onRetry={onRetry}
          onSelect={setSelected}
          onSelectCandidate={onSelectCandidate}
          result={result}
          selected={selected}
        />
      ) : null}
    </div>
  );
}

function ServiceEvidenceResult({
  onOpenService,
  onRetry,
  onSelect,
  onSelectCandidate,
  result,
  selected,
}: {
  readonly onOpenService?: (name: string) => void;
  readonly onRetry: () => void;
  readonly onSelect: (selection: EvidenceSelection | null) => void;
  readonly onSelectCandidate?: (candidate: AmbiguousServiceCandidate) => void;
  readonly result: ServiceEvidenceGraphResult;
  readonly selected: EvidenceSelection | null;
}): React.JSX.Element {
  const { graph, packet, serviceName, storyError, truth } = result;

  if (storyError !== null) {
    const ambiguous = parseAmbiguousServiceError(storyError, serviceName);
    if (ambiguous !== null && ambiguous.candidates.length > 0 && onSelectCandidate !== undefined) {
      return (
        <Panel title={serviceName || "Service"} className="seg-result">
          <StudioAmbiguousPicker
            candidates={ambiguous.candidates}
            onRetry={onRetry}
            onSelect={onSelectCandidate}
            selector={ambiguous.selector}
            truncated={ambiguous.truncated}
          />
        </Panel>
      );
    }
    return (
      <Panel title={serviceName || "Service"} className="seg-result">
        <ErrorBar onRetry={onRetry}>
          {storyError.code}: {storyError.message}
        </ErrorBar>
        <p className="seg-muted">
          No service-story evidence is shown because the source route did not return a packet.
        </p>
      </Panel>
    );
  }

  if (packet === null) {
    return (
      <Panel title={serviceName || "Service"} className="seg-result">
        <div className="seg-state" role="status">
          <strong>No visualization packet returned.</strong>
        </div>
      </Panel>
    );
  }

  const title = packet.title || serviceName || "Service story";

  return (
    <Panel
      className="seg-result"
      title={title}
      action={
        onOpenService !== undefined && serviceName.length > 0 ? (
          <button className="btn ghost" onClick={() => onOpenService(serviceName)} type="button">
            Open service
          </button>
        ) : undefined
      }
    >
      <TruthLine truth={truth} />
      <TruncationNotice packet={packet} />

      {!packet.supported ? (
        <div className="seg-state" role="status">
          <strong>No renderable subgraph for this service story.</strong>
          <p>
            The derive route returned an unsupported packet; nothing is invented to fill the gap.
          </p>
          <StateList title="Limitations" values={packet.limitations} />
          <NextCalls calls={packet.recommendedNextCalls} />
        </div>
      ) : graph.nodes.length === 0 ? (
        <div className="seg-state" role="status">
          <strong>No graph rows returned for this service story.</strong>
          <p>The packet is supported but carried no nodes to render.</p>
          <StateList title="Limitations" values={packet.limitations} />
        </div>
      ) : (
        <>
          <p className="seg-limits">
            {limitsLine(packet.limits, graph.nodes.length, graph.edges.length)}
          </p>
          <NodeTypeLegend types={uniqueNodeTypes(packet.nodes)} />
          <GraphCanvas
            graph={graph}
            height={420}
            onSelect={(node) => onSelect({ kind: "node", id: node.id })}
            selectedId={selected?.kind === "node" ? selected.id : undefined}
          />
          <ServiceStoryRelationshipList
            edges={packet.edges}
            nodes={packet.nodes}
            onSelect={onSelect}
            selected={selected}
          />
          <SelectedEvidence packet={packet} selected={selected} onClose={() => onSelect(null)} />
          <StateList title="Limitations" values={packet.limitations} />
          <NextCalls calls={packet.recommendedNextCalls} />
        </>
      )}
    </Panel>
  );
}

// SelectedEvidence renders the shared inline evidence panel for the selected
// graph node or evidence-lane relationship pill. It renders nothing when
// nothing is selected or the selection is absent from the packet.
function SelectedEvidence({
  onClose,
  packet,
  selected,
}: {
  readonly onClose: () => void;
  readonly packet: Packet;
  readonly selected: EvidenceSelection | null;
}): React.JSX.Element | null {
  if (selected === null) {
    return null;
  }
  const panelData = visualizationEvidencePanelData(packet, selected);
  if (panelData === null) {
    return null;
  }
  return <EvidencePanel data={panelData} onClose={onClose} />;
}
