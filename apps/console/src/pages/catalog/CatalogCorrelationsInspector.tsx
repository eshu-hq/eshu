// pages/catalog/CatalogCorrelationsInspector.tsx
// Inspector drawer for a selected service-catalog correlation row (#12801).

import { Link, useInRouterContext } from "react-router";

import { driftTone, evidenceStateTone, outcomeTone } from "./catalogTabState";
import type { CatalogCorrelationRow, CatalogEvidenceSummaryData } from "../../api/catalogWorkbench";
import { Badge, Panel } from "../../components/atoms";

export interface CatalogCorrelationsInspectorProps {
  readonly correlation: CatalogCorrelationRow | null;
  readonly evidenceSummary: CatalogEvidenceSummaryData | null;
}

function SafeLink({
  className,
  label,
  to,
}: {
  readonly className?: string;
  readonly label: string;
  readonly to: string;
}): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <Link className={className} to={to}>
      {label}
    </Link>
  ) : (
    <a className={className} href={to}>
      {label}
    </a>
  );
}

export function CatalogCorrelationsInspector({
  correlation,
  evidenceSummary,
}: CatalogCorrelationsInspectorProps): React.JSX.Element {
  const local = evidenceSummary?.localDescriptors ?? null;
  const external = evidenceSummary?.externalCatalogConfirmation ?? null;

  if (!correlation) {
    return (
      <div data-testid="catalog-correlation-inspector">
        <Panel sub="Select a row" title="Correlation Inspector">
          <p className="t-mut">
            Select a correlation row to inspect drift diagnostics, candidate repositories, anchor
            keys, and local descriptor evidence.
          </p>
          {local || external ? (
            <div className="catalog-wb-subsec">
              <h4>Scope Evidence Summary</h4>
              <dl className="catalog-wb-kv">
                {local ? (
                  <>
                    <dt>Local descriptors</dt>
                    <dd>
                      <Badge tone={evidenceStateTone(local.state)}>{local.state}</Badge>{" "}
                      <span className="t-mut">
                        {local.count > 0 ? `${local.count} facts` : local.reason || "0 facts"}
                      </span>
                    </dd>
                  </>
                ) : null}
                {external ? (
                  <>
                    <dt>External catalog</dt>
                    <dd>
                      <Badge tone={evidenceStateTone(external.state)}>{external.state}</Badge>{" "}
                      <span className="t-mut">
                        {external.count > 0
                          ? `${external.count} confirmed`
                          : external.reason || "0 confirmed"}
                      </span>
                    </dd>
                  </>
                ) : null}
              </dl>
            </div>
          ) : null}
        </Panel>
      </div>
    );
  }

  const repoHref = correlation.repositoryId
    ? `/repositories/${encodeURIComponent(correlation.repositoryId)}/source`
    : null;
  const explorerHref = `/explorer?q=${encodeURIComponent(
    correlation.serviceId || correlation.entityRef || correlation.displayName,
  )}`;

  return (
    <div data-testid="catalog-correlation-inspector">
      <Panel
        sub={correlation.correlationId}
        title={correlation.displayName || correlation.entityRef || "Correlation"}
      >
        <div className="catalog-wb-badge-row" style={{ marginBottom: 12 }}>
          <Badge tone={outcomeTone(correlation.outcome)}>{correlation.outcome}</Badge>
          {correlation.driftStatus ? (
            <Badge tone={driftTone(correlation.driftStatus)}>{correlation.driftStatus}</Badge>
          ) : null}
          {correlation.driftKind ? <Badge tone="ember">{correlation.driftKind}</Badge> : null}
          {correlation.provenanceOnly ? <Badge tone="warn">provenance only</Badge> : null}
          {correlation.provider ? <Badge>{correlation.provider}</Badge> : null}
        </div>

        <dl className="catalog-wb-kv">
          <dt>Entity ref</dt>
          <dd className="mono">{correlation.entityRef || "—"}</dd>
          <dt>Entity type</dt>
          <dd>{correlation.entityType || "—"}</dd>
          <dt>Owner ref</dt>
          <dd className="mono">{correlation.ownerRef || "—"}</dd>
          <dt>Repository</dt>
          <dd className="mono">{correlation.repositoryId || "—"}</dd>
          <dt>Service</dt>
          <dd className="mono">{correlation.serviceId || "—"}</dd>
          <dt>Workload</dt>
          <dd className="mono">{correlation.workloadId || "—"}</dd>
          <dt>Tier / Lifecycle</dt>
          <dd>{[correlation.tier, correlation.lifecycle].filter(Boolean).join(" · ") || "—"}</dd>
          <dt>Reason</dt>
          <dd>{correlation.reason || "—"}</dd>
        </dl>

        {correlation.candidateRepositoryIds.length > 0 ? (
          <div className="catalog-wb-subsec">
            <h4>Candidate Repositories ({correlation.candidateRepositoryIds.length})</h4>
            <ul className="catalog-wb-list">
              {correlation.candidateRepositoryIds.map((repoId) => (
                <li className="mono" key={repoId}>
                  <SafeLink
                    className="catalog-repository-link"
                    label={repoId}
                    to={`/repositories/${encodeURIComponent(repoId)}/source`}
                  />
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        {correlation.requiredAnchorKeys.length > 0 ? (
          <div className="catalog-wb-subsec">
            <h4>Required Anchor Keys</h4>
            <div className="catalog-wb-badge-row">
              {correlation.requiredAnchorKeys.map((key) => (
                <Badge key={key}>{key}</Badge>
              ))}
            </div>
          </div>
        ) : null}

        {correlation.evidenceFactIds.length > 0 ? (
          <div className="catalog-wb-subsec">
            <h4>Evidence Facts ({correlation.evidenceFactIds.length})</h4>
            <ul className="catalog-wb-list">
              {correlation.evidenceFactIds.map((factId) => (
                <li className="mono catalog-wb-subcell" key={factId}>
                  {factId}
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        {local && local.facts.length > 0 ? (
          <div className="catalog-wb-subsec">
            <h4>Local Descriptor Facts ({local.facts.length})</h4>
            <ul className="catalog-wb-list">
              {local.facts.map((fact) => (
                <li className="catalog-wb-subcell" key={`${fact.factId}:${fact.sourceUri}`}>
                  <span className="mono">{fact.sourceUri || fact.factId}</span>
                  {fact.provider ? <span className="t-mut">{` · ${fact.provider}`}</span> : null}
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        <div className="catalog-wb-links">
          {repoHref ? (
            <SafeLink className="btn ghost" label="Open repository source" to={repoHref} />
          ) : null}
          <SafeLink className="btn ghost" label="Explore in Graph Explorer" to={explorerHref} />
        </div>
      </Panel>
    </div>
  );
}
