import type { DriftState, DriftSurfaceErrors } from "./cloudDriftLoad";
import { pageSub } from "./CloudDriftPresentation";
import {
  cloudDriftSurfaceLabel,
  cloudDriftSurfaceStatus,
  cloudDriftSurfaceValue,
} from "./CloudDriftSurfaceStatus";
import { StudioBentoStrip } from "../components/studio";
import "../components/studio/studioPrimitives.css";

export function CloudDriftSummary({
  awsEnabled,
  multiEnabled,
  state,
  surfaceErrors,
}: {
  readonly awsEnabled: boolean;
  readonly multiEnabled: boolean;
  readonly state: DriftState;
  readonly surfaceErrors: DriftSurfaceErrors;
}): React.JSX.Element {
  const multiStatus = cloudDriftSurfaceStatus(
    multiEnabled,
    state.multi !== null,
    surfaceErrors.multi,
  );
  const awsStatus = cloudDriftSurfaceStatus(awsEnabled, state.aws !== null, surfaceErrors.aws);
  const unmanagedStatus = cloudDriftSurfaceStatus(
    awsEnabled,
    state.unmanaged !== null,
    surfaceErrors.unmanaged,
  );
  const importPlanStatus = cloudDriftSurfaceStatus(
    awsEnabled,
    state.importPlan !== null,
    surfaceErrors.importPlan,
  );

  return (
    <div
      aria-label="Cloud drift surface status"
      className="cloud-drift-summary"
      data-aws-status={awsStatus}
      data-import-plan-status={importPlanStatus}
      data-multi-status={multiStatus}
      data-unmanaged-status={unmanagedStatus}
    >
      <StudioBentoStrip
        ariaLabel="Cloud drift posture"
        tiles={[
          {
            id: "multi",
            kicker: "Multi-cloud drift",
            sub:
              multiStatus === "loaded"
                ? pageSub(state.multi?.truncated)
                : cloudDriftSurfaceLabel(multiStatus),
            tone: "teal",
            value: cloudDriftSurfaceValue(multiStatus, state.multi?.totalFindingsCount ?? 0),
          },
          {
            id: "aws",
            kicker: "AWS drift",
            sub:
              awsStatus === "loaded" ? "bounded AWS findings" : cloudDriftSurfaceLabel(awsStatus),
            tone: "ember",
            value: cloudDriftSurfaceValue(awsStatus, state.aws?.totalFindingsCount ?? 0),
          },
          {
            id: "unmanaged",
            kicker: "Unmanaged",
            sub:
              unmanagedStatus === "loaded"
                ? "IaC management readback"
                : cloudDriftSurfaceLabel(unmanagedStatus),
            tone: "teal",
            value: cloudDriftSurfaceValue(
              unmanagedStatus,
              state.unmanaged?.totalFindingsCount ?? 0,
            ),
          },
          {
            id: "import-candidates",
            kicker: "Import candidates",
            sub:
              importPlanStatus === "loaded"
                ? `${state.importPlan?.refusedCount ?? 0} refused`
                : cloudDriftSurfaceLabel(importPlanStatus),
            tone: "violet",
            value: cloudDriftSurfaceValue(importPlanStatus, state.importPlan?.readyCount ?? 0),
          },
        ]}
      />
    </div>
  );
}
