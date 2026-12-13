// pages/drift/TerraformDriftResults.tsx
// One applied config-vs-state query: the abortable read, offset paging, the
// outcome summary, the projection note and fixed limitations, the findings
// table, and the evidence-atom inspector. Mounted under a key of the applied
// query, so paging and selection always start fresh for a new query.
import { useState } from "react";

import type { TerraformDriftFilters } from "./cloudDriftUrlState";
import { describedRead } from "./driftErrors";
import { TerraformDriftEvidenceInspector } from "./TerraformDriftEvidenceInspector";
import { outcomeTone, TerraformDriftFindingsTable } from "./TerraformDriftFindingsTable";
import type { EshuApiClient } from "../../api/client";
import { loadTerraformConfigStateDriftFindings } from "../../api/terraformConfigStateDrift";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { TruthPair } from "../CloudDriftPresentation";

const PAGE_LIMIT = 50;
const SURFACE = "Terraform config-vs-state drift";

export function TerraformDriftResults({
  applied,
  client,
}: {
  readonly applied: TerraformDriftFilters;
  readonly client: EshuApiClient | undefined;
}): React.JSX.Element {
  const [pageReq, setPageReq] = useState({ nonce: 0, offset: 0 });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const scopeId = applied.scopeId.trim();
  const scopeValid = scopeId.startsWith("state_snapshot:");
  const enabled = client !== undefined && scopeValid;

  const result = useAsyncResource(
    (signal) =>
      describedRead(SURFACE, () => {
        if (client === undefined) throw new Error("drift API client is not configured");
        return loadTerraformConfigStateDriftFindings(
          client,
          {
            address: applied.address,
            driftKinds: applied.driftKind ? [applied.driftKind] : undefined,
            limit: PAGE_LIMIT,
            offset: pageReq.offset,
            outcome: applied.outcome,
            scopeId,
          },
          { signal },
        );
      }),
    [pageReq],
    { enabled, fallbackError: `${SURFACE} failed`, initialLoading: enabled },
  );
  const page = result.data;
  const findings = page?.findings ?? [];
  const selected = findings.find((finding) => finding.factId === selectedId) ?? null;
  if (selected === null && selectedId !== null) setSelectedId(null);

  if (client === undefined) {
    return <p className="empty mt">Connect to an Eshu API to load config-vs-state drift.</p>;
  }
  if (scopeId === "") {
    return (
      <p className="empty mt">
        Enter a state snapshot scope ID (state_snapshot:…) to load config-vs-state drift.
      </p>
    );
  }
  if (!scopeValid) {
    return (
      <p className="empty mt" role="alert">
        Scope ID must be a Terraform state snapshot scope that starts with state_snapshot:.
      </p>
    );
  }

  return (
    <div className={selected ? "drift-tf-workbench has-inspector mt" : "drift-tf-workbench mt"}>
      <Panel
        className="flush drift-panel"
        title="Config-vs-state findings"
        sub={page?.story || `Active reducer drift findings for ${scopeId}`}
        action={page ? <TruthPair truth={page.truth} /> : null}
      >
        {result.loading ? <p className="empty">Loading config-state drift…</p> : null}
        {result.error ? (
          <p className="empty drift-error" role="alert">
            {result.error}
          </p>
        ) : null}
        {page ? (
          <>
            <div className="drift-outcome-groups" aria-label="Findings by outcome on this page">
              {page.outcomeGroups.length === 0 ? (
                <span className="t-mut">No findings on this page</span>
              ) : (
                page.outcomeGroups.map((group) => (
                  <Badge key={group.outcome} tone={outcomeTone(group.outcome)}>
                    {group.outcome} · {group.count}
                  </Badge>
                ))
              )}
              <span className="t-mut">
                {page.totalFindingsCount} total · {page.truthBasis || "reducer rows"}
              </span>
            </div>
            <details className="drift-limitations">
              <summary>Read-model note and limitations</summary>
              {page.graphProjectionNote ? <p>{page.graphProjectionNote}</p> : null}
              <ul>
                {page.limitations.map((limitation) => (
                  <li key={limitation}>{limitation}</li>
                ))}
              </ul>
            </details>
            {findings.length === 0 ? (
              <p className="empty">No config-vs-state drift findings matched this query.</p>
            ) : (
              <TerraformDriftFindingsTable
                findings={findings}
                onSelect={setSelectedId}
                selectedId={selected?.factId ?? null}
              />
            )}
            {page.offset > 0 || page.nextOffset !== null ? (
              <div className="pager-row">
                <span className="t-mut">
                  Findings {page.findingsCount === 0 ? 0 : page.offset + 1}–
                  {page.offset + page.findingsCount} of {page.totalFindingsCount}
                </span>
                <button
                  className="btn-ghost"
                  disabled={result.loading || (page.offset <= 0 && pageReq.offset <= 0)}
                  type="button"
                  onClick={() =>
                    setPageReq((current) => ({
                      nonce: current.nonce + 1,
                      offset: Math.max(0, page.offset - PAGE_LIMIT),
                    }))
                  }
                >
                  Previous
                </button>
                <button
                  className="btn-ghost active"
                  disabled={result.loading || page.nextOffset === null}
                  type="button"
                  onClick={() => {
                    if (page.nextOffset !== null) {
                      const next = page.nextOffset;
                      setPageReq((current) => ({ nonce: current.nonce + 1, offset: next }));
                    }
                  }}
                >
                  Next
                </button>
              </div>
            ) : null}
          </>
        ) : null}
      </Panel>
      {selected ? (
        <TerraformDriftEvidenceInspector finding={selected} onClose={() => setSelectedId(null)} />
      ) : null}
    </div>
  );
}
