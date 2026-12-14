// pages/deadCode/DeadCodeInvestigationInspector.tsx
// Side inspector for a selected candidate in the Dead-Code Investigation Packet (#12806).

import { Link, useInRouterContext } from "react-router";

import {
  codeGraphLinkForEntity,
  investigationBucketTone,
  sourceLinkFromHandle,
} from "./deadCodeTabState";
import type { InvestigationCandidateRow, InvestigationNextCall } from "../../api/deadCodeWorkbench";
import { Badge, Panel } from "../../components/atoms";

export interface DeadCodeInvestigationInspectorProps {
  readonly onClose: () => void;
  readonly onOpenCrossRepo: (repoId: string, language: string) => void;
  readonly recommendedNextCalls: readonly InvestigationNextCall[];
  readonly row: InvestigationCandidateRow;
}

export function DeadCodeInvestigationInspector({
  onClose,
  onOpenCrossRepo,
  recommendedNextCalls,
  row,
}: DeadCodeInvestigationInspectorProps): React.JSX.Element {
  const sourceHref = sourceLinkFromHandle(row.sourceHandle, {
    endLine: row.endLine,
    filePath: row.filePath,
    repoId: row.repoId,
    startLine: row.startLine,
  });

  const inRouter = useInRouterContext();
  const matchingCalls = recommendedNextCalls.filter(
    (call) => call.arguments.entity_id === undefined || call.arguments.entity_id === row.entityId,
  );

  return (
    <div data-testid="dead-code-investigation-inspector">
      <Panel
        action={
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        }
        sub={`${row.repoName || row.repoId || "corpus"} · ${row.language || "unknown"}`}
        title={row.name}
      >
        <div className="dead-code-badge-row" style={{ marginBottom: 12 }}>
          <Badge tone={investigationBucketTone(row.bucket)}>{row.bucket}</Badge>
          <Badge tone="neutral">{row.classification}</Badge>
          {row.weakIncomingOnly ? (
            <Badge tone="warn">weak incoming: {row.weakIncomingMethod || "repo_unique_name"}</Badge>
          ) : null}
          {row.permissionHiddenConsumer ? (
            <Badge tone="violet">permission_hidden_consumer</Badge>
          ) : null}
        </div>

        <dl className="dead-code-kv">
          <dt>Entity ID</dt>
          <dd className="mono">{row.entityId}</dd>
          <dt>Repository</dt>
          <dd className="mono">{row.repoId || "—"}</dd>
          <dt>Location</dt>
          <dd className="mono">
            {row.filePath ? `${row.filePath}${row.startLine ? `:${row.startLine}` : ""}` : "—"}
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

        {row.ambiguityReasons.length > 0 ? (
          <div className="dead-code-subsec">
            <h4>Ambiguity reasons</h4>
            <div className="dead-code-badge-row">
              {row.ambiguityReasons.map((reason) => (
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

        {matchingCalls.length > 0 ? (
          <div className="dead-code-subsec">
            <h4>Recommended drill-down calls</h4>
            <ul className="dead-code-evidence-list">
              {matchingCalls.map((call, idx) => (
                <li className="dead-code-evidence-item" key={`${call.tool}-${idx}`}>
                  <span className="mono">{call.tool}</span>
                  <span className="t-mut dead-code-subcell">{call.reason}</span>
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
          {row.repoId ? (
            <button
              className="btn-ghost"
              onClick={() => onOpenCrossRepo(row.repoId, row.language)}
              type="button"
            >
              Check cross-repo liveness
            </button>
          ) : null}
        </div>
      </Panel>
    </div>
  );
}
