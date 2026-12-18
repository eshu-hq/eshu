// pages/drift/RuntimeDriftTables.tsx
// The three runtime-tab tables. They stay direct children of
// .evidence-workbench in this order (provider-neutral, unmanaged, AWS) because
// the route catalog's live workflow and the feature map select them by
// position. Stacked cell content sits in a .drift-cell-stack div inside a
// plain <td>, so a flex cell never collapses its table column.
import { Link } from "react-router";

import type { RuntimeDriftActions } from "./useRuntimeDriftActions";
import type { RuntimeDriftSurfaces } from "./useRuntimeDriftSurfaces";
import type { UnmanagedCloudResourceFinding } from "../../api/cloudDrift";
import { Badge, Panel } from "../../components/atoms";
import { InvestigationEvidencePacketReader } from "../../components/InvestigationEvidencePacketReader";
import type { DriftState } from "../cloudDriftLoad";
import { EmptyRow, listText, TruthPair, UnmanagedRow } from "../CloudDriftPresentation";

export function MultiCloudDriftPanel({
  actions,
  surfaces,
}: {
  readonly actions: RuntimeDriftActions;
  readonly surfaces: RuntimeDriftSurfaces;
}): React.JSX.Element {
  const page = surfaces.multiPage;
  return (
    <Panel
      className="flush drift-panel"
      title="Provider-neutral runtime drift"
      sub={page?.story || "Bounded by canonical scope or provider alias"}
      action={
        page ? (
          <span className="row compact drift-panel-actions">
            <TruthPair truth={page.truth} />
            <button
              className="btn-ghost active"
              disabled={actions.packetBusy || !surfaces.hasScope}
              type="button"
              onClick={actions.loadPacket}
            >
              {actions.packetBusy ? "Loading packet..." : "Load drift evidence packet"}
            </button>
          </span>
        ) : null
      }
    >
      <div aria-label="Multi-cloud drift table" className="table-scroll" role="region" tabIndex={0}>
        <table className="tbl wide">
          <thead>
            <tr>
              <th>Resource</th>
              <th>Provider</th>
              <th>Finding</th>
              <th>Source state</th>
              <th>Evidence</th>
              <th>Safety</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {(page?.findings ?? []).map((finding) => (
              <tr key={finding.id}>
                <td>
                  <div className="drift-cell-stack">
                    <span className="t-name">{finding.canonicalResourceId || finding.id}</span>
                    <small>{finding.scopeId}</small>
                  </div>
                </td>
                <td>
                  {finding.provider ? (
                    <Badge tone="violet">{finding.provider}</Badge>
                  ) : (
                    <span className="t-mut">-</span>
                  )}
                </td>
                <td>
                  <div className="drift-cell-stack">
                    <span>{finding.findingKind || "-"}</span>
                    <small>
                      {finding.managementStatus
                        ? `management ${finding.managementStatus}`
                        : "management -"}
                    </small>
                  </div>
                </td>
                <td>
                  {finding.sourceState ? (
                    <Badge tone={finding.sourceState === "rejected" ? "crit" : "teal"}>
                      {finding.sourceState}
                    </Badge>
                  ) : (
                    "-"
                  )}
                </td>
                <td className="t-mut">{listText(finding.missingEvidence) || "complete"}</td>
                <td>{finding.safetyOutcome || "read_only"}</td>
                <td>
                  {finding.canonicalResourceId ? (
                    <Link
                      aria-label={`Open ${finding.canonicalResourceId} in Graph Explorer`}
                      className="drift-link"
                      to={`/explorer?q=${encodeURIComponent(finding.canonicalResourceId)}`}
                    >
                      Graph Explorer
                    </Link>
                  ) : (
                    <span className="t-mut">No canonical id</span>
                  )}
                </td>
              </tr>
            ))}
            {page && page.findings.length === 0 ? (
              <EmptyRow cols={7} text="No provider-neutral drift findings matched this scope." />
            ) : null}
          </tbody>
        </table>
      </div>
      {page && (surfaces.pageOffset > 0 || page.nextOffset) ? (
        <div className="pager-row">
          <span className="t-mut">
            {page.nextOffset
              ? `More multi-cloud drift available at offset ${page.nextOffset}`
              : `Showing multi-cloud drift from offset ${surfaces.pageOffset}`}
          </span>
          <button
            className="btn-ghost"
            disabled={surfaces.busy || surfaces.pageOffset <= 0}
            type="button"
            onClick={surfaces.previousPage}
          >
            Previous
          </button>
          <button
            className="btn-ghost active"
            disabled={surfaces.busy || !page.nextOffset}
            type="button"
            onClick={surfaces.nextPage}
          >
            Next multi-cloud drift page
          </button>
        </div>
      ) : null}
      {actions.packetError ? (
        <p className="empty drift-error" role="alert">
          Failed to load drift evidence packet: {actions.packetError}
        </p>
      ) : null}
      {actions.packet ? (
        <div className="mt drift-packet-inline">
          <InvestigationEvidencePacketReader packet={actions.packet.packet} />
        </div>
      ) : null}
    </Panel>
  );
}

export function UnmanagedPanel({
  actions,
  state,
}: {
  readonly actions: RuntimeDriftActions;
  readonly state: DriftState;
}): React.JSX.Element {
  const importByFindingId = new Map(
    (state.importPlan?.candidates ?? []).map((candidate) => [candidate.findingId, candidate]),
  );
  const onExplain = (finding: UnmanagedCloudResourceFinding): void => actions.explain(finding);
  return (
    <Panel
      className="flush drift-panel"
      title="Unmanaged resources"
      sub={state.unmanaged?.story || "AWS IaC management status and import candidate context"}
      action={state.unmanaged ? <TruthPair truth={state.unmanaged.truth} /> : null}
    >
      <div
        aria-label="Unmanaged resources table"
        className="table-scroll"
        role="region"
        tabIndex={0}
      >
        <table className="tbl wide">
          <thead>
            <tr>
              <th>Resource</th>
              <th>Status</th>
              <th>Missing evidence</th>
              <th>Import plan</th>
              <th>Safety</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {(state.unmanaged?.findings ?? []).map((finding) => (
              <UnmanagedRow
                candidate={importByFindingId.get(finding.id)}
                finding={finding}
                key={finding.id}
                onExplain={onExplain}
                pending={actions.explainPendingArn === finding.arn}
              />
            ))}
            {state.unmanaged && state.unmanaged.findings.length === 0 ? (
              <EmptyRow cols={6} text="No unmanaged-resource findings matched this AWS scope." />
            ) : null}
          </tbody>
        </table>
      </div>
    </Panel>
  );
}

export function AwsDriftPanel({ state }: { readonly state: DriftState }): React.JSX.Element {
  return (
    <Panel
      className="flush drift-panel"
      title="AWS runtime drift"
      sub={state.aws?.story || "Outcome and promotion posture for AWS reducer findings"}
      action={state.aws ? <TruthPair truth={state.aws.truth} /> : null}
    >
      <div aria-label="AWS runtime drift table" className="table-scroll" role="region" tabIndex={0}>
        <table className="tbl wide">
          <thead>
            <tr>
              <th>ARN</th>
              <th>Outcome</th>
              <th>Promotion</th>
              <th>Finding</th>
              <th>Evidence</th>
            </tr>
          </thead>
          <tbody>
            {(state.aws?.findings ?? []).map((finding) => (
              <tr key={finding.id}>
                <td className="t-name drift-wrap">
                  {finding.arn ? `runtime ${finding.arn}` : finding.id}
                </td>
                <td>{finding.outcome || "-"}</td>
                <td>{finding.promotionOutcome || "-"}</td>
                <td>{finding.findingKind || "-"}</td>
                <td className="t-mut">{listText(finding.missingEvidence) || "complete"}</td>
              </tr>
            ))}
            {state.aws && state.aws.findings.length === 0 ? (
              <EmptyRow cols={5} text="No AWS runtime drift findings matched this scope." />
            ) : null}
          </tbody>
        </table>
      </div>
    </Panel>
  );
}
