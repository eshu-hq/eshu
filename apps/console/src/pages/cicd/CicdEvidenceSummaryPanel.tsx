import { formatLabel } from "./cicdFormat";
import type { CICDRunCorrelationPage } from "../../api/cicdRunCorrelations";
import { fmt } from "../../console/types";

export function CicdEvidenceSummaryPanel({
  page,
}: {
  readonly page: CICDRunCorrelationPage;
}): React.JSX.Element {
  const summary = page.evidenceSummary;
  const staticArtifacts = summary.staticWorkflowArtifacts;
  const live = summary.liveRunCorrelations;
  const artifactBridge = summary.runArtifactEvidence;

  return (
    <div className="cicd-evidence">
      {summary.reason ? <p className="cicd-evidence-reason">{summary.reason}</p> : null}

      <div className="cicd-evidence-block">
        <span>Static workflow artifacts</span>
        <strong>
          {formatLabel(staticArtifacts.state)} | {fmt(staticArtifacts.count)}
        </strong>
        <small>
          {formatLabel(staticArtifacts.evidenceClass || staticArtifacts.reason || "no detail")}
        </small>
        <small className="mono">
          {fmt(staticArtifacts.imageRefCount)} image refs | {fmt(staticArtifacts.unresolvedCount)}{" "}
          unresolved | {fmt(staticArtifacts.ambiguousCount)} ambiguous
        </small>
        {staticArtifacts.candidatePoolStatus === "unknown_at_limit" ? (
          <p className="cicd-warning-note" role="status">
            Candidate pool reached the 5,000-file scan limit; workflow coverage beyond the first
            5,000 path-ordered files is unknown.
          </p>
        ) : null}
        {staticArtifacts.paths.length > 0 ? (
          <ul className="cicd-path-list">
            {staticArtifacts.paths.map((path) => (
              <li className="mono" key={path}>
                {path}
              </li>
            ))}
          </ul>
        ) : null}
        {staticArtifacts.truncated ? (
          <small>Displayed workflow paths truncated to 20 entries.</small>
        ) : null}
      </div>

      <div className="cicd-evidence-block">
        <span>Live run correlations</span>
        <strong>
          {formatLabel(live.state)} | {fmt(live.count)}
          {live.truncated ? " (truncated)" : ""}
        </strong>
        {live.reason ? <small>{live.reason}</small> : null}
      </div>

      <div className="cicd-evidence-block">
        <span>Run artifact evidence</span>
        <strong>
          {formatLabel(artifactBridge.state)} | {fmt(artifactBridge.count)}
        </strong>
        <small className="mono">
          {fmt(artifactBridge.artifactDigestCount)} digests | {fmt(artifactBridge.imageRefCount)}{" "}
          image refs | {fmt(artifactBridge.ambiguousCount)} ambiguous
        </small>
        {artifactBridge.reason ? <small>{artifactBridge.reason}</small> : null}
      </div>

      <div className="cicd-missing">
        <strong>Missing evidence</strong>
        {summary.missingEvidence.map((gap) => (
          <span key={gap}>{formatLabel(gap)}</span>
        ))}
        {summary.missingEvidence.length === 0 ? <span>no missing-hop classes</span> : null}
      </div>
    </div>
  );
}
