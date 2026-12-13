import { Link } from "react-router";

import { formatTimestamp } from "./cicdFormat";
import { safeExternalHref, type CicdCorrelationFormState } from "./cicdUrlState";
import type { CICDDeploymentRow, CICDRunRow } from "../../api/cicdReadModels";

export function CicdRunInspector({
  onClose,
  onPivotCorrelate,
  row,
}: {
  readonly onClose: () => void;
  readonly onPivotCorrelate: (target: Partial<CicdCorrelationFormState>) => void;
  readonly row: CICDRunRow;
}): React.JSX.Element {
  const providerHref = safeExternalHref(row.url);
  return (
    <aside
      aria-label="Workflow run inspector"
      className="cicd-inspector"
      data-testid="cicd-run-inspector"
    >
      <div className="cicd-inspector-head">
        <div>
          <p className="cicd-inspector-kicker">Workflow run</p>
          <h3>{row.workflowName || row.runId}</h3>
        </div>
        <button
          aria-label="Close workflow run inspector"
          className="btn-ghost"
          onClick={onClose}
          type="button"
        >
          Close
        </button>
      </div>
      <dl className="cicd-fields">
        <InspectorField label="Run ID" mono value={row.runId} />
        <InspectorField
          label="Run number / attempt"
          mono
          value={`#${row.runNumber || "—"} / ${row.runAttempt}`}
        />
        <InspectorField label="Provider" mono value={row.provider} />
        <InspectorField label="Scope ID" mono value={row.scopeId} />
        <InspectorField label="Repository" mono value={row.repositoryId} />
        <InspectorField label="Workflow path" mono value={row.workflowPath} />
        <InspectorField label="Branch" mono value={row.branch} />
        <InspectorField label="Commit SHA" mono value={row.commitSha} />
        <InspectorField label="Environment" mono value={row.environment} />
        <InspectorField label="Event" mono value={row.event} />
        <InspectorField
          label="Status / Result"
          mono
          value={[row.status, row.result].filter(Boolean).join(" / ")}
        />
        <InspectorField label="Actor" mono value={row.actor} />
        <InspectorField label="Triggering actor" mono value={row.triggeringActor} />
        <InspectorField label="Started at" mono value={formatTimestamp(row.startedAt)} />
        <InspectorField
          label="Provider updated"
          mono
          value={formatTimestamp(row.providerUpdatedAt)}
        />
        <InspectorField label="Observed at" mono value={formatTimestamp(row.observedAt)} />
        <InspectorField label="Fact ID" mono value={row.factId} />
      </dl>
      <div className="cicd-links cicd-inspector-actions">
        <button
          className="btn-ghost active"
          onClick={() =>
            onPivotCorrelate({
              ...(row.environment ? { environment: row.environment } : {}),
              provider: row.provider,
              providerRunId: row.runId,
              repositoryId: row.repositoryId,
            })
          }
          type="button"
        >
          Correlate run
        </button>
        {row.repositoryId ? (
          <Link
            className="btn-ghost"
            to={`/repositories/${encodeURIComponent(row.repositoryId)}/source`}
          >
            Repository
          </Link>
        ) : null}
        {providerHref ? (
          <a className="btn-ghost" href={providerHref} rel="noopener noreferrer" target="_blank">
            Provider run
          </a>
        ) : null}
      </div>
    </aside>
  );
}

export function CicdDeploymentInspector({
  onClose,
  onPivotCorrelate,
  row,
}: {
  readonly onClose: () => void;
  readonly onPivotCorrelate: (target: Partial<CicdCorrelationFormState>) => void;
  readonly row: CICDDeploymentRow;
}): React.JSX.Element {
  const envHref = safeExternalHref(row.environmentUrl);
  const logHref = safeExternalHref(row.logUrl);
  return (
    <aside
      aria-label="Deployment inspector"
      className="cicd-inspector"
      data-testid="cicd-deployment-inspector"
    >
      <div className="cicd-inspector-head">
        <div>
          <p className="cicd-inspector-kicker">Deployment</p>
          <h3 className="mono">{row.deploymentId}</h3>
        </div>
        <button
          aria-label="Close deployment inspector"
          className="btn-ghost"
          onClick={onClose}
          type="button"
        >
          Close
        </button>
      </div>
      <dl className="cicd-fields">
        <InspectorField label="Provider" mono value={row.provider} />
        <InspectorField label="Task" mono value={row.task} />
        <InspectorField label="Scope ID" mono value={row.scopeId} />
        <InspectorField label="Repository" mono value={row.repositoryId} />
        <InspectorField label="Environment" mono value={row.environment} />
        <InspectorField label="Original environment" mono value={row.originalEnvironment} />
        <InspectorField
          label="Production environment"
          mono
          value={
            row.productionEnvironment === null ? "—" : row.productionEnvironment ? "true" : "false"
          }
        />
        <InspectorField
          label="Transient environment"
          mono
          value={
            row.transientEnvironment === null ? "—" : row.transientEnvironment ? "true" : "false"
          }
        />
        <InspectorField label="Branch" mono value={row.branch} />
        <InspectorField label="Commit SHA" mono value={row.commitSha} />
        <InspectorField label="Status" mono value={row.status} />
        <InspectorField label="Status ID" mono value={row.statusId} />
        <InspectorField label="Created at" mono value={formatTimestamp(row.providerCreatedAt)} />
        <InspectorField
          label="Provider updated"
          mono
          value={formatTimestamp(row.providerUpdatedAt)}
        />
        <InspectorField label="Observed at" mono value={formatTimestamp(row.observedAt)} />
        <InspectorField label="Fact ID" mono value={row.factId} />
      </dl>
      <div className="cicd-links cicd-inspector-actions">
        <button
          className="btn-ghost active"
          onClick={() =>
            onPivotCorrelate({
              commitSha: row.commitSha,
              environment: row.environment,
              repositoryId: row.repositoryId,
            })
          }
          type="button"
        >
          Correlate deployment
        </button>
        {row.repositoryId ? (
          <Link
            className="btn-ghost"
            to={`/repositories/${encodeURIComponent(row.repositoryId)}/source`}
          >
            Repository
          </Link>
        ) : null}
        {envHref ? (
          <a className="btn-ghost" href={envHref} rel="noopener noreferrer" target="_blank">
            Environment URL
          </a>
        ) : null}
        {logHref ? (
          <a className="btn-ghost" href={logHref} rel="noopener noreferrer" target="_blank">
            Deployment logs
          </a>
        ) : null}
      </div>
    </aside>
  );
}

function InspectorField({
  label,
  mono = false,
  value,
}: {
  readonly label: string;
  readonly mono?: boolean;
  readonly value: string;
}): React.JSX.Element {
  return (
    <div className="cicd-field">
      <dt>{label}</dt>
      <dd className={mono ? "mono" : undefined}>{value || "—"}</dd>
    </div>
  );
}
