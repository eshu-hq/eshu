// pages/drift/ManagementExplanationPanel.tsx
// Exact-resource drilldown for one unmanaged resource: the reducer story,
// safety gate, and evidence groups from POST
// /api/v0/iac/management-status/explain.
import type { IaCManagementExplanation } from "../../api/cloudDrift";
import { Panel } from "../../components/atoms";

export function ManagementExplanationPanel({
  error,
  explanation,
}: {
  readonly error: string;
  readonly explanation: IaCManagementExplanation | null;
}): React.JSX.Element {
  return (
    <Panel
      title="Management explanation"
      sub={explanation?.arn || "Exact-resource evidence drilldown"}
    >
      {error ? <p className="empty">Failed to explain management status: {error}</p> : null}
      {explanation ? (
        <div className="evidence-card-list">
          <div className="evidence-card">
            <strong className="drift-wrap">{explanation.story}</strong>
            <span className="t-mut">Safety gate: {explanation.safetyOutcome || "read_only"}</span>
          </div>
          {explanation.evidenceGroups.map((group) => (
            <div className="evidence-card" key={group.layer}>
              <strong>
                {group.layer || "evidence"} · {group.count}
              </strong>
              {group.evidence.map((item) => (
                <div className="drift-cell-stack mono t-mut" key={item.id}>
                  <span>{item.evidenceType}</span>
                  <small>
                    {item.key} · {item.value}
                  </small>
                </div>
              ))}
            </div>
          ))}
        </div>
      ) : (
        <p className="empty">
          Select an unmanaged resource to inspect its reducer evidence groups.
        </p>
      )}
    </Panel>
  );
}
