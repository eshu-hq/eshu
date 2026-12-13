// pages/impact/ImpactDeploymentTab.tsx
// Deployment-chain /impact evidence tab (#12722). Renders the full trace
// section; its Inspect pivots resolve against every switchable graph, so an
// entity on the verified deployment graph switches the graph mode before it is
// selected. Lazy-loaded by ImpactEvidenceTabs.
import type { ImpactEvidenceTabProps } from "./ImpactAffectedPanel";
import { ImpactSectionPanel } from "./ImpactSectionPanel";
import { DeploymentTraceSummary } from "../ImpactDeploymentSummary";

export default function ImpactDeploymentTab({
  canInspectEntity,
  onInspectEntity,
  review,
}: ImpactEvidenceTabProps): React.JSX.Element {
  return (
    <ImpactSectionPanel section={review?.deploymentTrace ?? null} title="Deployment chain">
      {review?.deploymentTrace.status === "ready" ? (
        <DeploymentTraceSummary
          canInspectEntity={canInspectEntity}
          onInspectEntity={onInspectEntity}
          trace={review.deploymentTrace.data}
        />
      ) : null}
    </ImpactSectionPanel>
  );
}
