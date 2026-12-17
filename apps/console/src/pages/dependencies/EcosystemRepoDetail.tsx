// pages/dependencies/EcosystemRepoDetail.tsx
// Detail pane of the Repository Graph tab: one repository's summary, its
// outgoing typed edges (enriched with file-level evidence drilldown from
// GET /api/v0/repositories/{id}/context and /api/v0/evidence/relationships/{id}),
// and its incoming dependents (the reverse blast radius).
import { useState } from "react";
import { Link } from "react-router";

import type { EshuApiClient } from "../../api/client";
import type {
  EcosystemEdge,
  EcosystemRepository,
  IncomingEdge,
} from "../../api/eshuEcosystemGraph";
import { ecosystemRepoKey, resolveEdgeTarget } from "../../api/eshuEcosystemGraph";
import {
  findEdgeEvidenceSummary,
  loadRelationshipEvidenceDrilldown,
  loadRepositoryDependencyEvidence,
  type DependencyEdgeEvidenceSummary,
  type RelationshipEvidenceDrilldown,
} from "../../api/relationshipEvidence";
import { Badge } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

// chainsSelector picks the repository selector the Package Chains tab uses.
export function chainsSelector(repo: EcosystemRepository): string {
  return repo.id || repo.repoSlug || repo.name;
}

function sourcePath(id: string): string {
  return `/repositories/${encodeURIComponent(id)}/source`;
}

function sourceFilePath(repoId: string, filePath: string, lineNumber: number | null): string {
  const params = new URLSearchParams({ path: filePath });
  if (lineNumber !== null && lineNumber > 0) {
    params.set("lineStart", String(lineNumber));
  }
  return `/repositories/${encodeURIComponent(repoId)}/source?${params.toString()}`;
}

export function EcosystemRepoDetail({
  client,
  repo,
  repos,
  incoming,
  onSelect,
  onOpenChains,
}: {
  readonly client?: EshuApiClient;
  readonly repo: EcosystemRepository;
  readonly repos: readonly EcosystemRepository[];
  readonly incoming: readonly IncomingEdge[];
  readonly onSelect: (key: string) => void;
  readonly onOpenChains: (repository: string) => void;
}): React.JSX.Element {
  const hasSummary = repo.fileCount !== null || repo.entityCount !== null;
  const [expandedEdge, setExpandedEdge] = useState<{
    readonly repoId: string;
    readonly resolvedId: string;
  } | null>(null);
  const activeResolvedId =
    expandedEdge !== null && expandedEdge.repoId === repo.id ? expandedEdge.resolvedId : "";

  const [evidenceNonce, setEvidenceNonce] = useState(0);
  const contextEvidence = useAsyncResource<readonly DependencyEdgeEvidenceSummary[]>(
    (signal) =>
      client !== undefined && repo.id !== ""
        ? loadRepositoryDependencyEvidence(client, repo.id, { signal })
        : Promise.resolve([]),
    [client, repo.id, evidenceNonce],
    {
      enabled: client !== undefined && repo.id !== "" && repo.edges.length > 0,
      fallbackError: "Dependency file evidence could not be loaded.",
      initialLoading: false,
      resetDataOnReload: true,
    },
  );
  const edgeSummaries = contextEvidence.data ?? [];

  const drilldown = useAsyncResource<RelationshipEvidenceDrilldown>(
    (signal) => {
      if (client === undefined || activeResolvedId === "") {
        return Promise.reject(new Error("Evidence drilldown unavailable"));
      }
      return loadRelationshipEvidenceDrilldown(client, activeResolvedId, { signal });
    },
    [client, activeResolvedId],
    {
      enabled: client !== undefined && activeResolvedId !== "",
      fallbackError: "Could not load referencing file evidence.",
      initialLoading: false,
      resetDataOnReload: true,
    },
  );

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
      {contextEvidence.error !== null && repo.edges.length > 0 ? (
        <div className="dep-edge-evidence-meta" role="alert">
          <span>{contextEvidence.error}</span>
          <button className="link-btn" onClick={() => setEvidenceNonce((n) => n + 1)} type="button">
            Retry evidence
          </button>
        </div>
      ) : null}
      {repo.edges.length === 0 ? (
        <p className="t-mut">No outgoing cross-repo edges in this graph.</p>
      ) : (
        <ul className="plain-list">
          {repo.edges.map((edge, index) => (
            <OutgoingEdgeRow
              activeResolvedId={activeResolvedId}
              drilldown={drilldown}
              edge={edge}
              key={`${edge.targetId || edge.target}-${edge.verb}-${edge.sourceTool}-${index}`}
              onSelect={onSelect}
              onToggleEvidence={(resolvedId) =>
                setExpandedEdge((current) =>
                  current !== null &&
                  current.repoId === repo.id &&
                  current.resolvedId === resolvedId
                    ? null
                    : { repoId: repo.id, resolvedId },
                )
              }
              repos={repos}
              sourceRepoId={repo.id}
              sourceRepoName={repo.name}
              summary={findEdgeEvidenceSummary(edgeSummaries, edge)}
            />
          ))}
        </ul>
      )}

      <h4 className="section-label dep-detail-heading">Incoming dependents ({incoming.length})</h4>
      {incoming.length === 0 ? (
        <p className="t-mut">No repository in this graph depends on {repo.name || "it"}.</p>
      ) : (
        <ul className="plain-list">
          {incoming.map((dependent, index) => {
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

function OutgoingEdgeRow({
  activeResolvedId,
  drilldown,
  edge,
  onSelect,
  onToggleEvidence,
  repos,
  sourceRepoId,
  sourceRepoName,
  summary,
}: {
  readonly activeResolvedId: string;
  readonly drilldown: {
    readonly data: RelationshipEvidenceDrilldown | null;
    readonly error: string | null;
    readonly loading: boolean;
  };
  readonly edge: EcosystemEdge;
  readonly onSelect: (key: string) => void;
  readonly onToggleEvidence: (resolvedId: string) => void;
  readonly repos: readonly EcosystemRepository[];
  readonly sourceRepoId: string;
  readonly sourceRepoName: string;
  readonly summary: DependencyEdgeEvidenceSummary | undefined;
}): React.JSX.Element {
  const target = resolveEdgeTarget(repos, edge);
  const label = edge.target || edge.targetId || "—";
  const resolvedId = summary?.resolvedId ?? "";
  const isExpanded = resolvedId !== "" && activeResolvedId === resolvedId;
  const evidenceData =
    isExpanded && drilldown.data?.resolvedId === resolvedId ? drilldown.data : null;

  return (
    <li className="dep-edge-item">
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
        {resolvedId !== "" ? (
          <button
            aria-expanded={isExpanded}
            className="link-btn"
            data-testid={`verify-edge-${resolvedId}`}
            onClick={() => onToggleEvidence(resolvedId)}
            type="button"
          >
            {isExpanded ? "Hide file evidence" : "Verify file evidence"}
          </button>
        ) : null}
        {edge.targetId !== "" ? (
          <Link to={sourcePath(edge.targetId)} aria-label={`Browse ${label} source →`}>
            source →
          </Link>
        ) : null}
      </span>

      {summary && (summary.rationale || summary.evidenceCount !== null) ? (
        <div className="dep-edge-evidence-meta">
          {summary.evidenceCount !== null ? (
            <span>
              {summary.evidenceCount} evidence {summary.evidenceCount === 1 ? "fact" : "facts"}
            </span>
          ) : null}
          {summary.confidence !== null ? (
            <span>· {Math.round(summary.confidence * 100)}% confidence</span>
          ) : null}
          {summary.rationale ? <span>· {summary.rationale}</span> : null}
        </div>
      ) : null}

      {isExpanded ? (
        <div className="dep-edge-evidence-box" data-testid="dep-edge-evidence-box">
          {drilldown.loading && evidenceData === null ? (
            <span className="t-mut">Loading referencing files…</span>
          ) : drilldown.error !== null && evidenceData === null ? (
            <span className="t-mut">{drilldown.error}</span>
          ) : evidenceData !== null ? (
            <>
              {evidenceData.rationale ? <div>{evidenceData.rationale}</div> : null}
              {evidenceData.citations.length > 0 ? (
                <ul className="dep-evidence-file-list">
                  {evidenceData.citations.map((citation, idx) => {
                    const linkRepoId = evidenceData.sourceRepoId || sourceRepoId;
                    return (
                      <li className="dep-evidence-file-row" key={`${citation.filePath}-${idx}`}>
                        {citation.filePath !== "" && linkRepoId !== "" ? (
                          <Link
                            className="dep-evidence-file-link"
                            to={sourceFilePath(linkRepoId, citation.filePath, citation.lineNumber)}
                          >
                            {citation.filePath}
                            {citation.lineNumber !== null ? `:${citation.lineNumber}` : ""}
                          </Link>
                        ) : citation.filePath !== "" ? (
                          <span className="mono">{citation.filePath}</span>
                        ) : null}
                        {citation.kind !== "" ? (
                          <Badge tone="neutral">{citation.kind}</Badge>
                        ) : null}
                        {citation.matchedValue !== "" ? (
                          <span className="mono t-mut">{citation.matchedValue}</span>
                        ) : null}
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <span className="t-mut">
                  No file-level preview recorded for this edge.{" "}
                  {sourceRepoId !== "" ? (
                    <Link to={sourcePath(sourceRepoId)}>Browse {sourceRepoName || "source"} →</Link>
                  ) : null}
                </span>
              )}
            </>
          ) : null}
        </div>
      ) : null}
    </li>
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
    <div>
      <div className="section-label">{label}</div>
      <div className="repo-cell-badges">
        {values.map((value) => (
          <Badge key={value} tone={tone}>
            {value}
          </Badge>
        ))}
      </div>
    </div>
  );
}
