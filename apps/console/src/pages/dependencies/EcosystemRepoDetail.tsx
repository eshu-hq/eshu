// pages/dependencies/EcosystemRepoDetail.tsx
// Detail pane of the Repository Graph tab: one repository's summary, its
// outgoing typed edges, and its incoming dependents (the reverse blast
// radius). Edges whose target is in the loaded graph pivot the selection;
// a non-empty server id adds a direct source link. Ids from servers before
// the additive id fields are empty, so those links are omitted, not guessed.
import { Link } from "react-router";

import type { EcosystemRepository, IncomingEdge } from "../../api/eshuEcosystemGraph";
import { ecosystemRepoKey, resolveEdgeTarget } from "../../api/eshuEcosystemGraph";
import { Badge } from "../../components/atoms";

// chainsSelector picks the repository selector the Package Chains tab uses.
export function chainsSelector(repo: EcosystemRepository): string {
  return repo.id || repo.repoSlug || repo.name;
}

function sourcePath(id: string): string {
  return `/repositories/${encodeURIComponent(id)}/source`;
}

export function EcosystemRepoDetail({
  repo,
  repos,
  incoming,
  onSelect,
  onOpenChains,
}: {
  readonly repo: EcosystemRepository;
  readonly repos: readonly EcosystemRepository[];
  readonly incoming: readonly IncomingEdge[];
  readonly onSelect: (key: string) => void;
  readonly onOpenChains: (repository: string) => void;
}): React.JSX.Element {
  const hasSummary = repo.fileCount !== null || repo.entityCount !== null;
  return (
    <div className="dep-detail">
      {repo.repoSlug !== "" ? <p className="repo-cell-slug mono">{repo.repoSlug}</p> : null}
      {hasSummary ? (
        <dl className="surface-dl">
          <div>
            <dt>Files</dt>
            <dd>{repo.fileCount ?? "—"}</dd>
          </div>
          <div>
            <dt>Entities</dt>
            <dd>{repo.entityCount ?? "—"}</dd>
          </div>
        </dl>
      ) : null}
      <BadgeList label="Languages" values={repo.languages} tone="neutral" />
      <BadgeList label="Entity types" values={repo.entityTypes} tone="neutral" />

      <h4 className="section-label dep-detail-heading">
        Outgoing dependencies ({repo.edges.length})
      </h4>
      {repo.edges.length === 0 ? (
        <p className="t-mut">No outgoing cross-repo edges in this graph.</p>
      ) : (
        <ul className="plain-list">
          {repo.edges.map((edge, index) => {
            const target = resolveEdgeTarget(repos, edge);
            const label = edge.target || edge.targetId || "—";
            return (
              <li key={`${edge.targetId || edge.target}-${edge.verb}-${edge.sourceTool}-${index}`}>
                <span className="repo-cell-badges">
                  {target ? (
                    <button
                      type="button"
                      className="link-btn"
                      onClick={() => onSelect(ecosystemRepoKey(target))}
                      aria-label={`Show ${label} in the graph`}
                    >
                      {label}
                    </button>
                  ) : (
                    <span className="t-name">{label}</span>
                  )}
                  <EdgeBadges verb={edge.verb} sourceTool={edge.sourceTool} />
                  {edge.targetId !== "" ? (
                    <Link to={sourcePath(edge.targetId)} aria-label={`Browse ${label} source →`}>
                      source →
                    </Link>
                  ) : null}
                </span>
              </li>
            );
          })}
        </ul>
      )}

      <h4 className="section-label dep-detail-heading">Incoming dependents ({incoming.length})</h4>
      {incoming.length === 0 ? (
        <p className="t-mut">No repository in this graph depends on {repo.name || "it"}.</p>
      ) : (
        <ul className="plain-list">
          {incoming.map((dependent, index) => {
            // Same key rule as ecosystemRepoKey: id, then slug, then name.
            const key = dependent.sourceId || dependent.sourceSlug || dependent.sourceName;
            const label = dependent.sourceName || dependent.sourceSlug || dependent.sourceId;
            return (
              <li key={`${key}-${dependent.verb}-${dependent.sourceTool}-${index}`}>
                <span className="repo-cell-badges">
                  <button
                    type="button"
                    className="link-btn"
                    onClick={() => onSelect(key)}
                    aria-label={`Show ${label} in the graph`}
                  >
                    {label}
                  </button>
                  <EdgeBadges verb={dependent.verb} sourceTool={dependent.sourceTool} />
                </span>
              </li>
            );
          })}
        </ul>
      )}

      <div className="row dep-detail-actions">
        {repo.id !== "" ? (
          <Link to={sourcePath(repo.id)} className="btn-ghost active">
            Browse source →
          </Link>
        ) : null}
        <button
          type="button"
          className="btn-ghost"
          onClick={() => onOpenChains(chainsSelector(repo))}
        >
          View package chains →
        </button>
      </div>
    </div>
  );
}

function EdgeBadges({
  verb,
  sourceTool,
}: {
  readonly verb: string;
  readonly sourceTool: string;
}): React.JSX.Element {
  return (
    <>
      {verb !== "" ? <Badge tone="violet">{verb}</Badge> : null}
      {sourceTool !== "" ? <Badge tone="teal">{sourceTool}</Badge> : null}
    </>
  );
}

function BadgeList({
  label,
  values,
  tone,
}: {
  readonly label: string;
  readonly values: readonly string[];
  readonly tone: "neutral" | "teal";
}): React.JSX.Element | null {
  if (values.length === 0) return null;
  return (
    <>
      <div className="section-label dep-detail-heading">{label}</div>
      <div className="repo-cell-badges">
        {values.map((value) => (
          <Badge key={value} tone={tone}>
            {value}
          </Badge>
        ))}
      </div>
    </>
  );
}
