import { Link } from "react-router";

import { classToken, formatLabel } from "./cicdFormat";
import type { CICDRunCorrelationRow } from "../../api/cicdRunCorrelations";

export function CicdCorrelationInspector({
  onClose,
  row,
}: {
  readonly onClose: () => void;
  readonly row: CICDRunCorrelationRow;
}): React.JSX.Element {
  return (
    <aside
      aria-label="Correlation detail inspector"
      className="cicd-inspector"
      data-testid="cicd-correlation-inspector"
    >
      <div className="cicd-inspector-head">
        <div>
          <p className="cicd-inspector-kicker">Correlation detail</p>
          <h3 className="mono">{row.correlationId}</h3>
        </div>
        <button
          aria-label="Close correlation inspector"
          className="btn-ghost"
          onClick={onClose}
          type="button"
        >
          Close
        </button>
      </div>

      <div className="cicd-inspector-badges">
        <span className={`cicd-outcome cicd-outcome-${classToken(row.outcome)}`}>
          {formatLabel(row.outcome)}
        </span>
        {row.environmentEvidence === "deploy_event" ? (
          <span className="cicd-env-badge cicd-env-deploy">deploy event</span>
        ) : row.environmentEvidence === "declared" ? (
          <span className="cicd-env-badge cicd-env-declared">declared</span>
        ) : null}
        {row.provenanceOnly ? (
          <span className="cicd-env-badge cicd-env-declared">provenance only</span>
        ) : null}
      </div>

      <dl className="cicd-fields">
        <Field label="Correlation kind" mono value={row.correlationKind} />
        <Field label="Provider" mono value={row.provider} />
        <Field
          label="Run / Attempt"
          mono
          value={[row.runId, row.runAttempt ? `#${row.runAttempt}` : ""].filter(Boolean).join(" ")}
        />
        <Field label="Repository" mono value={row.repositoryId} />
        <Field label="Commit SHA" mono value={row.commitSha} />
        <Field label="Environment" mono value={row.environment} />
        <Field label="Environment evidence" mono value={row.environmentEvidence || "none"} />
        <Field label="Provenance only" mono value={row.provenanceOnly ? "true" : "false"} />
        <Field label="Canonical writes" mono value={String(row.canonicalWrites)} />
        <Field label="Canonical target" mono value={row.canonicalTarget} />
        <Field label="Artifact digest" mono value={row.artifactDigest} />
        <Field label="Image ref" mono value={row.imageRef} />
        <Field label="Reason" value={row.reason} />
      </dl>

      <div className="cicd-inspector-section">
        <strong>Evidence fact IDs ({row.evidenceFactIds.length})</strong>
        {row.evidenceFactIds.length > 0 ? (
          <ul className="cicd-fact-list">
            {row.evidenceFactIds.map((factId) => (
              <li className="mono" key={factId}>
                {factId}
              </li>
            ))}
          </ul>
        ) : (
          <p className="empty">No evidence fact IDs recorded.</p>
        )}
      </div>

      <div className="cicd-links cicd-inspector-actions">
        {row.repositoryId ? (
          <Link
            className="btn-ghost"
            to={`/repositories/${encodeURIComponent(row.repositoryId)}/source`}
          >
            Repository
          </Link>
        ) : null}
        {row.canonicalTarget ? (
          <Link
            className="btn-ghost"
            to={`/impact?kind=service&target=${encodeURIComponent(row.canonicalTarget)}`}
          >
            Impact
          </Link>
        ) : null}
      </div>
    </aside>
  );
}

function Field({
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
