// pages/drift/RuntimeDriftTab.tsx
// Runtime & unmanaged drift view of the /cloud-drift workbench (#12733). The
// toolbar edits a draft; the page owns the applied filters in the URL. The
// results are keyed by (applied filters, retry counter), so a new scope, a
// Reset, or a deliberate re-submit remounts them: every read still in flight
// for the old scope is aborted and can never paint over the new one.
import { ManagementExplanationPanel } from "./ManagementExplanationPanel";
import { AwsDriftPanel, MultiCloudDriftPanel, UnmanagedPanel } from "./RuntimeDriftTables";
import { useRuntimeDriftActions } from "./useRuntimeDriftActions";
import { useRuntimeDriftSurfaces } from "./useRuntimeDriftSurfaces";
import type { EshuApiClient } from "../../api/client";
import { surfaceErrorMessage } from "../CloudDriftPresentation";
import type { DriftFilters } from "../CloudDriftQuery";
import { CloudDriftSummary } from "../CloudDriftSummary";
import { CloudDriftToolbar } from "../CloudDriftToolbar";

export function RuntimeDriftTab({
  applied,
  client,
  draft,
  onDraft,
  onReset,
  onSubmit,
  runKey,
}: {
  readonly applied: DriftFilters;
  readonly client: EshuApiClient | undefined;
  readonly draft: DriftFilters;
  readonly onDraft: (filters: DriftFilters) => void;
  readonly onReset: () => void;
  readonly onSubmit: () => void;
  readonly runKey: string;
}): React.JSX.Element {
  return (
    <>
      <CloudDriftToolbar draft={draft} onDraft={onDraft} onReset={onReset} onSubmit={onSubmit} />
      <RuntimeDriftResults applied={applied} client={client} key={runKey} />
    </>
  );
}

function RuntimeDriftResults({
  applied,
  client,
}: {
  readonly applied: DriftFilters;
  readonly client: EshuApiClient | undefined;
}): React.JSX.Element {
  const surfaces = useRuntimeDriftSurfaces(client, applied);
  const actions = useRuntimeDriftActions(client, applied);
  const surfaceError = surfaceErrorMessage(surfaces.errors);

  return (
    <>
      <CloudDriftSummary
        awsEnabled={surfaces.awsEnabled}
        multiEnabled={surfaces.multiEnabled}
        state={surfaces.state}
        surfaceErrors={surfaces.errors}
      />
      {!surfaces.hasScope ? (
        <p className="empty mt">Enter a scope or account to load drift evidence.</p>
      ) : null}
      {surfaces.busy ? <p className="empty mt">Loading drift findings...</p> : null}
      {surfaceError ? (
        <p className="src-err mt" role="alert">
          Failed to load drift findings: {surfaceError}
        </p>
      ) : null}
      {surfaces.pageError ? (
        <p className="src-err mt" role="alert">
          Failed to load multi-cloud drift page at offset {surfaces.pageOffset}:{" "}
          {surfaces.pageError}
        </p>
      ) : null}
      <div className="evidence-workbench mt">
        <MultiCloudDriftPanel actions={actions} surfaces={surfaces} />
        <UnmanagedPanel actions={actions} state={surfaces.state} />
        <AwsDriftPanel state={surfaces.state} />
        <ManagementExplanationPanel
          error={actions.explainError}
          explanation={actions.explanation}
        />
      </div>
    </>
  );
}
