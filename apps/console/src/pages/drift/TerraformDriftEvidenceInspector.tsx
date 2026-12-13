// pages/drift/TerraformDriftEvidenceInspector.tsx
// Evidence-atom inspector for one config-vs-state finding: every reducer
// atom (address, drift kind, config, state, prior generation, and any
// module-resolution reason) with its source system, scope, and confidence.
// A scoped grant may have removed an atom's scope_id; the inspector shows
// that as withheld rather than as a blank. It is a plain region, not a
// dialog, and it never takes focus on open.
import { findingLabel, outcomeTone } from "./TerraformDriftFindingsTable";
import type { TerraformConfigStateDriftFinding } from "../../api/terraformConfigStateDrift";
import { Badge } from "../../components/atoms";

export function TerraformDriftEvidenceInspector({
  finding,
  onClose,
}: {
  readonly finding: TerraformConfigStateDriftFinding;
  readonly onClose: () => void;
}): React.JSX.Element {
  return (
    <div aria-label="Evidence atoms inspector" className="drift-inspector" role="region">
      <div className="drift-inspector-head">
        <div className="drift-cell-stack">
          <h3 className="drift-wrap">{findingLabel(finding)}</h3>
          <small className="mono drift-wrap">{finding.factId}</small>
        </div>
        <button className="btn-ghost" type="button" onClick={onClose}>
          Close inspector
        </button>
      </div>
      <dl className="surface-dl drift-inspector-facts">
        <div>
          <dt>Outcome</dt>
          <dd>
            <Badge tone={outcomeTone(finding.outcome)}>{finding.outcome || "-"}</Badge>
          </dd>
        </div>
        <div>
          <dt>Backend</dt>
          <dd className="mono">
            {finding.backendKind || "-"} · {finding.locatorHash || "-"}
          </dd>
        </div>
        <div>
          <dt>Candidate</dt>
          <dd className="mono">{finding.candidateId || "-"}</dd>
        </div>
      </dl>
      <h4 className="drift-inspector-sub">Reducer evidence atoms ({finding.evidence.length})</h4>
      {finding.evidence.length === 0 ? (
        <p className="empty">
          No evidence atoms: backend-owner resolution ran, but no per-address classification did.
        </p>
      ) : (
        <ul className="drift-atom-list">
          {finding.evidence.map((atom, index) => (
            <li className="drift-atom" key={atom.id || `atom-${index}`}>
              <span className="drift-atom-type mono">{atom.evidenceType || "evidence"}</span>
              <span className="drift-wrap">
                <span className="mono">{atom.key || "value"}</span> ={" "}
                <strong className="mono">{atom.value || "-"}</strong>
              </span>
              <small className="drift-wrap">
                {atom.sourceSystem || "unknown source"} ·{" "}
                {atom.scopeId ? atom.scopeId : "scope withheld or not recorded"}
                {atom.confidence === null ? "" : ` · confidence ${atom.confidence.toFixed(2)}`}
              </small>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
