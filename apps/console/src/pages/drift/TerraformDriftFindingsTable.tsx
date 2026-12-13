// pages/drift/TerraformDriftFindingsTable.tsx
// Findings table for the Terraform config-vs-state tab. Ambiguous and
// unresolved findings carry no address or drift kind (no per-address
// classification ran), so the table says so instead of showing a blank; an
// ambiguous finding lists its competing owner repositories and how many a
// scoped grant withheld. Selecting a row opens the evidence-atom inspector;
// every row also has an explicit button so selection works from the keyboard.
import type { TerraformConfigStateDriftFinding } from "../../api/terraformConfigStateDrift";
import { Badge } from "../../components/atoms";

type Tone = "neutral" | "teal" | "ember" | "crit" | "warn" | "violet";

const OUTCOME_TONES: Readonly<Record<string, Tone>> = {
  ambiguous: "violet",
  derived: "warn",
  exact: "teal",
  unresolved: "ember",
};

export function outcomeTone(outcome: string): Tone {
  return OUTCOME_TONES[outcome] ?? "neutral";
}

export function findingLabel(finding: TerraformConfigStateDriftFinding): string {
  if (finding.address !== "") return finding.address;
  return finding.outcome === "unresolved"
    ? "No owning config repository resolved"
    : "Backend owner is ambiguous";
}

export function TerraformDriftFindingsTable({
  findings,
  onSelect,
  selectedId,
}: {
  readonly findings: readonly TerraformConfigStateDriftFinding[];
  readonly onSelect: (factId: string | null) => void;
  readonly selectedId: string | null;
}): React.JSX.Element {
  return (
    <div className="table-scroll">
      <table className="tbl wide drift-tf-table">
        <thead>
          <tr>
            <th>Resource address</th>
            <th>Drift kind</th>
            <th>Outcome</th>
            <th>Backend</th>
            <th>Confidence</th>
            <th>Owner candidates</th>
            <th>Actions</th>
          </tr>
        </thead>
        <tbody>
          {findings.map((finding) => {
            const selected = finding.factId === selectedId;
            return (
              <tr
                className={selected ? "drift-tf-row selected" : "drift-tf-row"}
                key={finding.factId}
                onClick={() => onSelect(selected ? null : finding.factId)}
              >
                <td>
                  <div className="drift-cell-stack">
                    <span className="t-name mono">{findingLabel(finding)}</span>
                    <small>{finding.generationId}</small>
                  </div>
                </td>
                <td>
                  {finding.driftKind ? (
                    <Badge tone="neutral">{finding.driftKind}</Badge>
                  ) : (
                    <span className="t-mut">not classified</span>
                  )}
                </td>
                <td>
                  <Badge tone={outcomeTone(finding.outcome)}>{finding.outcome || "-"}</Badge>
                </td>
                <td className="mono">{finding.backendKind || "-"}</td>
                <td>{finding.confidence.toFixed(2)}</td>
                <td>
                  <OwnerCandidates finding={finding} />
                </td>
                <td>
                  <button
                    aria-pressed={selected}
                    className="btn-ghost"
                    type="button"
                    onClick={(event) => {
                      event.stopPropagation();
                      onSelect(selected ? null : finding.factId);
                    }}
                  >
                    {selected ? "Hide evidence" : `Inspect evidence (${finding.evidence.length})`}
                  </button>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function OwnerCandidates({
  finding,
}: {
  readonly finding: TerraformConfigStateDriftFinding;
}): React.JSX.Element {
  const withheld = finding.ambiguousOwnerCandidatesWithheldCount;
  if (finding.ambiguousOwnerCandidates.length === 0 && withheld === 0) {
    return <span className="t-mut">-</span>;
  }
  return (
    <div className="drift-cell-stack">
      {finding.ambiguousOwnerCandidates.length > 0 ? (
        <ul className="drift-owner-list">
          {finding.ambiguousOwnerCandidates.map((candidate, index) => (
            <li className="mono" key={`${candidate.repoId}:${index}`}>
              {candidate.repoId || "unnamed repository"}
            </li>
          ))}
        </ul>
      ) : null}
      {withheld > 0 ? (
        <small>
          {withheld} more candidate{withheld === 1 ? "" : "s"} withheld outside your grant
        </small>
      ) : null}
    </div>
  );
}
