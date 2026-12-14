// pages/deadCode/DeadCodeCrossRepoInspector.tsx
// Side inspector for a selected cross-repo dead-code candidate (#12806).

import { Link, useInRouterContext } from "react-router";

import {
  codeGraphLinkForEntity,
  crossRepoBucketTone,
  sourceLinkFromHandle,
} from "./deadCodeTabState";
import type {
  CrossRepoCandidateRow,
  CrossRepoConsumerEvidenceItem,
  CrossRepoEvidenceDetail,
} from "../../api/deadCodeWorkbench";
import { Badge, Panel } from "../../components/atoms";

export interface DeadCodeCrossRepoInspectorProps {
  readonly boundaryEvidence: readonly CrossRepoConsumerEvidenceItem[];
  readonly evidenceDetail: CrossRepoEvidenceDetail;
  readonly evidenceDetailDrilldown: Readonly<Record<string, string>>;
  readonly onClose: () => void;
  readonly onRequestFullEvidence?: () => void;
  readonly row: CrossRepoCandidateRow;
}

export function DeadCodeCrossRepoInspector({
  boundaryEvidence,
  evidenceDetail,
  evidenceDetailDrilldown,
  onClose,
  onRequestFullEvidence,
  row,
}: DeadCodeCrossRepoInspectorProps): React.JSX.Element {
  const sourceHref = sourceLinkFromHandle(row.sourceHandle, {
    endLine: row.endLine,
    filePath: row.filePath,
    repoId: row.repoId,
    startLine: row.startLine,
  });
  const inRouter = useInRouterContext();
  const usingBoundary = row.consumerEvidenceSource === "repository_boundary";
  const displayedEvidence = usingBoundary ? boundaryEvidence : row.consumerEvidence;

  return (
    <div data-testid="dead-code-cross-repo-inspector">
      <Panel
        action={
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        }
        sub={`${row.repoName || row.repoId} · ${row.language || "unknown"}`}
        title={row.name}
      >
        <div className="dead-code-badge-row" style={{ marginBottom: 12 }}>
          <Badge tone={crossRepoBucketTone(row.bucket)}>{row.classification}</Badge>
          {row.confidenceLabel ? (
            <Badge tone="neutral">confidence: {row.confidenceLabel}</Badge>
          ) : null}
          {row.testOnlyConsumers ? <Badge tone="warn">test-only consumers</Badge> : null}
          {row.hiddenConsumerEvidenceCount > 0 ? (
            <Badge tone="violet">
              {row.hiddenConsumerEvidenceCount} hidden consumer
              {row.hiddenConsumerEvidenceCount === 1 ? "" : "s"}
            </Badge>
          ) : null}
          {usingBoundary ? <Badge tone="neutral">repository boundary fallback</Badge> : null}
        </div>

        <dl className="dead-code-kv">
          <dt>Entity ID</dt>
          <dd className="mono">{row.entityId}</dd>
          <dt>Location</dt>
          <dd className="mono">
            {row.filePath ? `${row.filePath}${row.startLine ? `:${row.startLine}` : ""}` : "—"}
          </dd>
          <dt>Evidence mode</dt>
          <dd className="mono">
            {evidenceDetail} ({row.consumerEvidenceCount} row item
            {row.consumerEvidenceCount === 1 ? "" : "s"})
          </dd>
          {row.docstringClipped ? (
            <>
              <dt>Docstring</dt>
              <dd className="t-mut">
                Clipped at 512 bytes (stored {row.docstringTotalBytes ?? "—"} bytes)
              </dd>
            </>
          ) : null}
        </dl>

        {row.needsEvidenceReasons.length > 0 ? (
          <div className="dead-code-subsec">
            <h4>Needs evidence reasons</h4>
            <div className="dead-code-badge-row">
              {row.needsEvidenceReasons.map((reason) => (
                <Badge key={reason} tone="warn">
                  {reason}
                </Badge>
              ))}
            </div>
          </div>
        ) : null}

        {row.suppressionReasons.length > 0 ? (
          <div className="dead-code-subsec">
            <h4>Suppression reasons</h4>
            <div className="dead-code-badge-row">
              {row.suppressionReasons.map((reason) => (
                <Badge key={reason} tone="violet">
                  {reason}
                </Badge>
              ))}
            </div>
          </div>
        ) : null}

        <div className="dead-code-subsec">
          <h4>
            {usingBoundary
              ? `Repository boundary evidence (${displayedEvidence.length})`
              : `Consumer evidence (${displayedEvidence.length})`}
          </h4>
          {displayedEvidence.length > 0 ? (
            <ul className="dead-code-evidence-list">
              {displayedEvidence.map((item, idx) => (
                <li
                  className="dead-code-evidence-item"
                  key={`${item.consumerRepoId}-${item.relationshipType}-${idx}`}
                >
                  <div className="dead-code-badge-row">
                    <span className="mono">{item.consumerRepoName || item.consumerRepoId}</span>
                    {item.relationshipType ? (
                      <Badge tone="neutral">{item.relationshipType}</Badge>
                    ) : null}
                    {item.confidenceLabel ? (
                      <Badge tone="teal">{item.confidenceLabel}</Badge>
                    ) : null}
                    {item.itemCount !== null ? (
                      <Badge tone="neutral">{item.itemCount} items</Badge>
                    ) : null}
                  </div>
                  {item.citation ? (
                    <span className="mono t-mut dead-code-subcell">{item.citation}</span>
                  ) : null}
                  {item.reason ? (
                    <span className="t-mut dead-code-subcell">{item.reason}</span>
                  ) : null}
                </li>
              ))}
            </ul>
          ) : (
            <p className="t-mut dead-code-subcell">No active consumer evidence recorded.</p>
          )}
          {evidenceDetail === "handles" && Object.keys(evidenceDetailDrilldown).length > 0 ? (
            <div className="dead-code-badge-row" style={{ marginTop: 8 }}>
              <span className="t-mut dead-code-subcell">
                {evidenceDetailDrilldown.full_rows ?? "Grouped handle summary active."}
              </span>
              {onRequestFullEvidence ? (
                <button className="btn-ghost" onClick={onRequestFullEvidence} type="button">
                  Switch to full evidence
                </button>
              ) : null}
            </div>
          ) : null}
        </div>

        {row.evidenceCitations.length > 0 ? (
          <div className="dead-code-subsec">
            <h4>Evidence citations</h4>
            <ul className="dead-code-evidence-list">
              {row.evidenceCitations.map((citation) => (
                <li className="mono t-mut dead-code-subcell" key={citation}>
                  {citation}
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        <div className="dead-code-inspector-links">
          {sourceHref ? (
            inRouter ? (
              <Link className="btn-ghost" to={sourceHref}>
                Open source
              </Link>
            ) : (
              <a className="btn-ghost" href={sourceHref}>
                Open source
              </a>
            )
          ) : null}
          {inRouter ? (
            <Link className="btn-ghost" to={codeGraphLinkForEntity(row.repoId, row.entityId)}>
              Open code graph
            </Link>
          ) : (
            <a className="btn-ghost" href={codeGraphLinkForEntity(row.repoId, row.entityId)}>
              Open code graph
            </a>
          )}
        </div>
      </Panel>
    </div>
  );
}
