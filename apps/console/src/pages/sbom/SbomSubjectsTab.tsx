// pages/sbom/SbomSubjectsTab.tsx
// Tab 1 (Subjects & Provenance) of the SBOM & Attestations Workbench (#12782).
// Preserves the route-catalog contract ([aria-label="SBOM evidence workbench"]
// tbody .t-name, exact empty copy, and unavailable copy) while adding group_by
// switching, server filters, offset pagination, and keyset-paged provenance
// drilldown with zero raw useEffect.

import { useState, type FormEvent } from "react";

import { SbomProvenancePanel } from "./SbomProvenancePanel";
import { SbomSubjectsFilters, type SbomSubjectsFilterDraft } from "./SbomSubjectsFilters";
import {
  isUnknownBucket,
  shortDigest,
  type SbomQueryState,
  type SbomWorkbenchTab,
} from "./sbomTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadSbomAttachmentsPage,
  type SbomAttachmentDetailRow,
  type SbomAttachmentInventoryData,
  type SbomAttachmentsPageData,
  type SbomSectionPage,
} from "../../api/sbomWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import {
  resolveExactEntityValue,
  type StudioEntityOption,
} from "../../components/studio/StudioEntityPicker";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

interface SbomSubjectsTabProps {
  readonly canLoad: boolean;
  readonly client: EshuApiClient | undefined;
  readonly inRouter: boolean;
  readonly inventoryError: string | null;
  readonly inventoryLoading: boolean;
  readonly inventoryPage: SbomSectionPage<SbomAttachmentInventoryData> | null;
  readonly offset: number;
  readonly onNextOffset: (next: number) => void;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly onPivot: (tab: SbomWorkbenchTab, patch: Readonly<Record<string, string | null>>) => void;
  readonly onPrevOffset: () => void;
  readonly onRetryInventory: () => void;
  readonly query: SbomQueryState;
  readonly repoOptions: readonly StudioEntityOption[];
  readonly serviceOptions: readonly StudioEntityOption[];
  readonly sourceLabel: string;
}

function draftFromQuery(query: SbomQueryState, syncedKey: string): SbomSubjectsFilterDraft {
  return {
    syncedKey,
    groupBy: query.groupBy,
    attachmentStatus: query.attachmentStatus,
    artifactKind: query.artifactKind,
    repositoryId: query.repositoryId,
    serviceId: query.serviceId,
    limit: query.limit,
  };
}

interface DetailAccum {
  readonly extraPages: readonly SbomAttachmentDetailRow[];
  readonly lastAfterId: string | null;
  readonly subject: string;
}

export function SbomSubjectsTab({
  canLoad,
  client,
  inRouter,
  inventoryError,
  inventoryLoading,
  inventoryPage,
  offset,
  onNextOffset,
  onPatchQuery,
  onPivot,
  onPrevOffset,
  onRetryInventory,
  query,
  repoOptions,
  serviceOptions,
  sourceLabel,
}: SbomSubjectsTabProps): React.JSX.Element {
  const syncedKey = [
    query.groupBy,
    query.attachmentStatus,
    query.artifactKind,
    query.repositoryId,
    query.serviceId,
    query.limit,
  ].join("|");
  const [draft, setDraft] = useState<SbomSubjectsFilterDraft>(() =>
    draftFromQuery(query, syncedKey),
  );
  if (draft.syncedKey !== syncedKey) setDraft(draftFromQuery(query, syncedKey));
  const [repoQuery, setRepoQuery] = useState("");
  const [serviceQuery, setServiceQuery] = useState("");

  const [selection, setSelection] = useState<{
    readonly syncedDigest: string;
    readonly value: string | null;
  }>({ syncedDigest: query.subjectDigest, value: query.subjectDigest || null });
  if (selection.syncedDigest !== query.subjectDigest) {
    setSelection({ syncedDigest: query.subjectDigest, value: query.subjectDigest || null });
  }
  const activeSubject =
    selection.syncedDigest === query.subjectDigest ? selection.value : query.subjectDigest || null;
  const setSelectedSubject = (next: string | null) =>
    setSelection({ syncedDigest: query.subjectDigest, value: next });
  const detailScopeKey = `${activeSubject ?? ""}|${query.attachmentStatus}|${query.artifactKind}|${query.repositoryId}|${query.serviceId}`;
  const [detailPager, setDetailPager] = useState<{
    readonly afterId: string | null;
    readonly nonce: number;
    readonly scope: string;
  }>({ scope: detailScopeKey, afterId: null, nonce: 0 });
  if (detailPager.scope !== detailScopeKey) {
    setDetailPager({ scope: detailScopeKey, afterId: null, nonce: 0 });
  }
  const activeAfterId = detailPager.scope === detailScopeKey ? detailPager.afterId : null;

  const [accum, setAccum] = useState<DetailAccum>({
    subject: detailScopeKey,
    extraPages: [],
    lastAfterId: null,
  });
  if (accum.subject !== detailScopeKey) {
    setAccum({ subject: detailScopeKey, extraPages: [], lastAfterId: null });
  }

  const detailEnabled = canLoad && activeSubject !== null && activeSubject !== "";
  const detailResource = useAsyncResource<SbomSectionPage<SbomAttachmentsPageData>>(
    (signal) =>
      loadSbomAttachmentsPage(
        client!,
        {
          subjectDigest: activeSubject ?? undefined,
          attachmentStatus: query.attachmentStatus || undefined,
          artifactKind: query.artifactKind || undefined,
          repositoryId: query.repositoryId || undefined,
          serviceId: query.serviceId || undefined,
          limit: 25,
          afterAttachmentId: activeAfterId ?? undefined,
        },
        { signal },
      ),
    [client, detailScopeKey, activeAfterId, detailPager.nonce],
    {
      enabled: detailEnabled,
      initialLoading: detailEnabled,
      resetDataOnReload: activeAfterId === null,
      fallbackError: "Attachment detail unavailable from this source.",
    },
  );

  const currentPageRows = detailResource.data?.data.attachments ?? [];
  const priorRows = accum.subject === detailScopeKey ? accum.extraPages : [];
  const mergedAttachments =
    activeAfterId === null
      ? currentPageRows
      : [
          ...priorRows,
          ...currentPageRows.filter(
            (r) => !priorRows.some((p) => p.attachmentId === r.attachmentId),
          ),
        ];

  const buckets = inventoryPage?.data.buckets ?? [];
  const groupBy = inventoryPage?.data.groupBy ?? query.groupBy;
  const inventoryUnavailable = !canLoad || inventoryError !== null;
  const truncated = inventoryPage?.data.truncated === true;
  const nextOffset = inventoryPage?.data.nextOffset ?? null;
  const panelSub =
    inventoryLoading && inventoryPage === null
      ? "loading…"
      : inventoryUnavailable
        ? "API not available"
        : buckets.length === 0
          ? "no subjects"
          : sourceLabel;

  const colHeading =
    groupBy === "attachment_status"
      ? "Attachment status"
      : groupBy === "artifact_kind"
        ? "Artifact kind"
        : "Subject digest";
  const countHeading =
    groupBy === "subject_digest" ? `${buckets.length} subjects` : `${buckets.length} buckets`;

  function onApplyFilters(event: FormEvent): void {
    event.preventDefault();
    const resolvedRepo = resolveExactEntityValue(
      repoQuery.trim() || draft.repositoryId.trim(),
      repoOptions,
    );
    const resolvedService = resolveExactEntityValue(
      serviceQuery.trim() || draft.serviceId.trim(),
      serviceOptions,
    );
    onPatchQuery({
      group_by: draft.groupBy,
      attachment_status: draft.attachmentStatus || null,
      artifact_kind: draft.artifactKind || null,
      repository_id: resolvedRepo || null,
      service_id: resolvedService || null,
      limit: draft.limit || "50",
    });
  }

  function onResetFilters(): void {
    setRepoQuery("");
    setServiceQuery("");
    setSelectedSubject(null);
    onPatchQuery({
      group_by: "subject_digest",
      attachment_status: null,
      artifact_kind: null,
      repository_id: null,
      service_id: null,
      subject_digest: null,
      limit: "50",
    });
  }

  function onBucketClick(dimension: string, value: string): void {
    if (isUnknownBucket(value)) return;
    if (dimension === "subject_digest") {
      setSelectedSubject(value);
      return;
    }
    if (dimension === "attachment_status") {
      onPatchQuery({ group_by: "subject_digest", attachment_status: value });
    } else if (dimension === "artifact_kind") {
      onPatchQuery({ group_by: "subject_digest", artifact_kind: value });
    }
  }

  function onLoadMoreDetail(): void {
    const nextAfter = detailResource.data?.data.nextAfterAttachmentId ?? null;
    if (!nextAfter) return;
    if (nextAfter !== activeAfterId) {
      setAccum({
        subject: detailScopeKey,
        extraPages: mergedAttachments,
        lastAfterId: nextAfter,
      });
    }
    setDetailPager({ scope: detailScopeKey, afterId: nextAfter, nonce: detailPager.nonce + 1 });
  }

  return (
    <div className="sbom-tab-body">
      <SbomSubjectsFilters
        draft={draft}
        onApply={onApplyFilters}
        onChange={setDraft}
        onRefresh={onRetryInventory}
        onRepoQueryChange={setRepoQuery}
        onReset={onResetFilters}
        onServiceQueryChange={setServiceQuery}
        repoOptions={repoOptions}
        serviceOptions={serviceOptions}
      />

      <div
        aria-label="SBOM evidence workbench"
        className="evidence-workbench evidence-workbench-wide"
      >
        <Panel
          action={
            inventoryPage?.truth ? <TruthChip level={uiTruth(inventoryPage.truth.level)} /> : null
          }
          className="flush"
          sub={panelSub}
          title={countHeading}
        >
          {inventoryError !== null ? (
            <div className="sbom-error-pad">
              <div className="sbom-error-bar" role="alert">
                <span>{inventoryError}</span>
                <button className="btn-ghost" onClick={onRetryInventory} type="button">
                  Retry
                </button>
              </div>
            </div>
          ) : null}

          {inventoryLoading && inventoryPage === null && inventoryError === null ? (
            <div className="conn-state compact" role="status">
              <div aria-hidden className="conn-spinner" />
              <p>Loading SBOM subjects…</p>
            </div>
          ) : (
            <div
              aria-label="SBOM subjects table"
              className="table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl sbom-table">
                <thead>
                  <tr>
                    <th>{colHeading}</th>
                    <th>Attachments</th>
                  </tr>
                </thead>
                <tbody>
                  {buckets.map((bucket) => {
                    const rowDim = bucket.dimension || groupBy;
                    const unknown = isUnknownBucket(bucket.value);
                    const isSel =
                      !unknown && rowDim === "subject_digest" && activeSubject === bucket.value;
                    const displayVal =
                      rowDim === "subject_digest" ? shortDigest(bucket.value) : bucket.value;
                    return (
                      <tr
                        className={isSel ? "is-sel" : undefined}
                        key={`${rowDim}:${bucket.value}`}
                        onClick={unknown ? undefined : () => onBucketClick(rowDim, bucket.value)}
                      >
                        <td
                          className="t-name mono sbom-digest-cell"
                          title={
                            unknown
                              ? "Unresolved subject buckets cannot be drilled down directly; filter in Attachments Explorer instead."
                              : bucket.value
                          }
                        >
                          {unknown ? (
                            <span className="t-mut">{displayVal}</span>
                          ) : (
                            <button
                              className="sbom-bucket-btn mono"
                              onClick={(e) => {
                                e.stopPropagation();
                                onBucketClick(rowDim, bucket.value);
                              }}
                              type="button"
                            >
                              {displayVal}
                            </button>
                          )}
                        </td>
                        <td>
                          <Badge tone="teal">{bucket.count}</Badge>
                        </td>
                      </tr>
                    );
                  })}
                  {buckets.length === 0 ? (
                    <tr>
                      <td className="empty" colSpan={2}>
                        {inventoryUnavailable
                          ? "SBOM evidence unavailable — requires the sbom-attestation collector and reducer read model."
                          : "No SBOM/attestation subjects from this source."}
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          )}

          {truncated || offset > 0 ? (
            <div className="pager-row">
              <span className="t-mut sbom-subcell">
                {truncated
                  ? "More subjects available — use Next or narrow scope."
                  : `Showing offset ${offset} (${buckets.length} rows)`}
              </span>
              <button
                className="btn-ghost"
                disabled={offset <= 0 || inventoryLoading}
                onClick={onPrevOffset}
                type="button"
              >
                Previous
              </button>
              <button
                className="btn-ghost"
                disabled={!truncated || nextOffset === null || inventoryLoading}
                onClick={() => {
                  if (nextOffset !== null) onNextOffset(nextOffset);
                }}
                type="button"
              >
                Next
              </button>
            </div>
          ) : null}
        </Panel>

        <SbomProvenancePanel
          activeSubject={activeSubject}
          detailData={detailResource.data}
          detailError={detailResource.error}
          detailLoading={detailResource.loading}
          inRouter={inRouter}
          mergedAttachments={mergedAttachments}
          onLoadMore={onLoadMoreDetail}
          onPivot={onPivot}
          onRetry={() =>
            setDetailPager({
              scope: detailScopeKey,
              afterId: activeAfterId,
              nonce: detailPager.nonce + 1,
            })
          }
        />
      </div>
    </div>
  );
}
