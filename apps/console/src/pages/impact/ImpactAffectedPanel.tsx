// pages/impact/ImpactAffectedPanel.tsx
// Default /impact evidence tab (#12722): blast radius and change surface side by
// side. Every affected row can inspect its graph node (switching graph mode when
// needed), re-target the review, or open repository source when a canonical
// repo id is present. Lazy-loaded by ImpactEvidenceTabs.
import { useState } from "react";
import { Link } from "react-router";

import { impactNodeFacts, impactPivotHref, repositorySourceHref } from "./impactEntityPivots";
import { ImpactEntityList, ImpactSectionPanel, type ImpactEntityRow } from "./ImpactSectionPanel";
import type { ChangeSurfaceInvestigation, ChangeSurfaceSymbol } from "../../api/changeSurface";
import type { ImpactReview } from "../../api/impactReviewTypes";

export interface ImpactEvidenceTabProps {
  readonly canInspectEntity: (entityId: string) => boolean;
  readonly onInspectEntity: (entityId: string) => void;
  readonly review: ImpactReview | null;
  readonly search: URLSearchParams;
}

const SYMBOL_PREVIEW = 5;

export default function ImpactAffectedPanel({
  canInspectEntity,
  onInspectEntity,
  review,
  search,
}: ImpactEvidenceTabProps): React.JSX.Element {
  const blastRows: readonly ImpactEntityRow[] =
    review?.blast.status === "ready"
      ? review.blast.data.affected.map((entity) => ({
          detail: [entity.repoId, entity.tier, entity.risk, `hop ${entity.hops}`]
            .filter(Boolean)
            .join(" · "),
          inspectId: entity.repoId ?? entity.repo,
          investigateHref: impactPivotHref("repository", entity.repo, search),
          name: entity.repo,
          sourceHref:
            entity.repoId !== undefined && entity.repoId.startsWith("repository:")
              ? repositorySourceHref(entity.repoId)
              : undefined,
        }))
      : [];

  return (
    <div className="impact-evidence-grid impact-evidence-grid-2">
      <ImpactSectionPanel section={review?.blast ?? null} title="Blast radius">
        <ImpactEntityList
          canInspectEntity={canInspectEntity}
          empty="No transitive dependents returned."
          onInspectEntity={onInspectEntity}
          rows={blastRows}
        />
      </ImpactSectionPanel>
      <ImpactSectionPanel section={review?.changeSurface ?? null} title="Change surface">
        {review?.changeSurface.status === "ready" ? (
          <ChangeSurfaceSummary
            canInspectEntity={canInspectEntity}
            investigation={review.changeSurface.data}
            onInspectEntity={onInspectEntity}
            search={search}
          />
        ) : null}
      </ImpactSectionPanel>
    </div>
  );
}

function ChangeSurfaceSummary({
  canInspectEntity,
  investigation,
  onInspectEntity,
  search,
}: {
  readonly canInspectEntity: (entityId: string) => boolean;
  readonly investigation: ChangeSurfaceInvestigation;
  readonly onInspectEntity: (entityId: string) => void;
  readonly search: URLSearchParams;
}): React.JSX.Element {
  const rows: readonly ImpactEntityRow[] = [
    ...investigation.directImpact,
    ...investigation.transitiveImpact,
  ].map((node) => {
    const facts = impactNodeFacts(node);
    const pivotTarget = facts.kind === "resource" ? node.id : node.name;
    return {
      detail: [node.repoId, node.environment, `depth ${node.depth}`].filter(Boolean).join(" · "),
      inspectId: node.id || node.name,
      investigateHref:
        facts.kind !== null && pivotTarget.trim().length > 0
          ? impactPivotHref(facts.kind, pivotTarget.trim(), search)
          : undefined,
      name: node.name,
      sourceHref: node.repoId.startsWith("repository:")
        ? repositorySourceHref(node.repoId)
        : undefined,
    };
  });
  return (
    <div className="impact-summary-block">
      <div className="impact-mini-stats">
        <span>{investigation.impact.directCount} direct</span>
        <span>{investigation.impact.transitiveCount} deeper</span>
        <span>{investigation.coverage.queryShape.replace(/_/g, " ")}</span>
      </div>
      <ImpactEntityList
        canInspectEntity={canInspectEntity}
        empty="No affected entities returned."
        onInspectEntity={onInspectEntity}
        rows={rows}
      />
      {investigation.codeSurface.symbols.length > 0 ? (
        <CodeSurfaceSymbols symbols={investigation.codeSurface.symbols} />
      ) : null}
    </div>
  );
}

function CodeSurfaceSymbols({
  symbols,
}: {
  readonly symbols: readonly ChangeSurfaceSymbol[];
}): React.JSX.Element {
  const [expanded, setExpanded] = useState(false);
  const visible = expanded ? symbols : symbols.slice(0, SYMBOL_PREVIEW);
  return (
    <>
      <div className="section-label">Code surface</div>
      <div className="impact-entity-list">
        {visible.map((symbol, index) => (
          <article key={`${symbol.entityId}:${symbol.relativePath}:${index}`}>
            {symbol.repoId.startsWith("repository:") && symbol.path.length > 0 ? (
              <Link
                aria-label={`Open ${symbol.name} in ${symbol.path}`}
                to={repositorySourceHref(symbol.repoId, symbol.path)}
              >
                <strong>{symbol.name}</strong>
              </Link>
            ) : (
              <strong>{symbol.name}</strong>
            )}
            <span>{symbol.relativePath}</span>
          </article>
        ))}
      </div>
      {symbols.length > SYMBOL_PREVIEW ? (
        <button
          aria-expanded={expanded}
          className="btn-ghost"
          onClick={() => setExpanded((current) => !current)}
          type="button"
        >
          {expanded ? "Show fewer" : `Show all (${symbols.length})`}
        </button>
      ) : null}
    </>
  );
}
