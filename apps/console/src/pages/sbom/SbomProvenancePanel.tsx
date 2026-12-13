// pages/sbom/SbomProvenancePanel.tsx
// Right-hand provenance drilldown panel for Tab 1 (Subjects & Provenance),
// displaying keyset-paged SbomAttachmentCards, loading/empty/error states,
// and Load-more error recovery (#12782).

import { SbomAttachmentCard } from "./SbomAttachmentCard";
import { shortDigest, type SbomWorkbenchTab } from "./sbomTabState";
import type {
  SbomAttachmentDetailRow,
  SbomAttachmentsPageData,
  SbomSectionPage,
} from "../../api/sbomWorkbench";
import { Panel, TruthChip } from "../../components/atoms";
import { uiTruth } from "../../console/types";

interface SbomProvenancePanelProps {
  readonly activeSubject: string | null;
  readonly detailData: SbomSectionPage<SbomAttachmentsPageData> | null;
  readonly detailError: string | null;
  readonly detailLoading: boolean;
  readonly inRouter: boolean;
  readonly mergedAttachments: readonly SbomAttachmentDetailRow[];
  readonly onLoadMore: () => void;
  readonly onPivot: (tab: SbomWorkbenchTab, patch: Readonly<Record<string, string | null>>) => void;
  readonly onRetry: () => void;
}

export function SbomProvenancePanel({
  activeSubject,
  detailData,
  detailError,
  detailLoading,
  inRouter,
  mergedAttachments,
  onLoadMore,
  onPivot,
  onRetry,
}: SbomProvenancePanelProps): React.JSX.Element {
  return (
    <Panel
      action={detailData?.truth ? <TruthChip level={uiTruth(detailData.truth.level)} /> : null}
      sub={activeSubject ? shortDigest(activeSubject) : "select a subject"}
      title="Attestation provenance"
    >
      {!activeSubject ? (
        <p className="empty">Select a subject digest to see its attachments and provenance.</p>
      ) : detailLoading && mergedAttachments.length === 0 ? (
        <div className="conn-state compact" role="status">
          <div aria-hidden className="conn-spinner" />
          <p>Loading provenance…</p>
        </div>
      ) : detailError !== null && mergedAttachments.length === 0 ? (
        <div className="sbom-detail-err">
          <p className="empty">Attachment detail unavailable from this source.</p>
          <div className="sbom-error-bar" role="alert">
            <span>{detailError}</span>
            <button className="btn-ghost" onClick={onRetry} type="button">
              Retry
            </button>
          </div>
        </div>
      ) : mergedAttachments.length === 0 ? (
        <p className="empty">No attachments for this subject.</p>
      ) : (
        <div className="evidence-card-list">
          {mergedAttachments.map((att) => (
            <SbomAttachmentCard
              att={att}
              inRouter={inRouter}
              key={att.attachmentId}
              onBrowseComponents={(digest) => onPivot("components", { subject_digest: digest })}
            />
          ))}
          {detailError !== null ? (
            <div className="sbom-error-bar" role="alert">
              <span>{detailError}</span>
              <button className="btn-ghost" onClick={onRetry} type="button">
                Retry
              </button>
            </div>
          ) : null}
          {detailData?.data.truncated && detailData.data.nextAfterAttachmentId !== null ? (
            <div className="pager-row">
              <button
                className="btn-ghost"
                disabled={detailLoading}
                onClick={onLoadMore}
                type="button"
              >
                {detailLoading ? "Loading…" : "Load more attachments"}
              </button>
            </div>
          ) : null}
        </div>
      )}
    </Panel>
  );
}
