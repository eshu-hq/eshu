// pages/sbom/SbomAttachmentsTab.tsx
// Lazy-loaded Tab 2 (Attachments Explorer) over
// GET /api/v0/supply-chain/sbom-attestations/attachments (#12782). Supports
// all 6 Go scope anchors, closed enum filters, keyset Load more pagination,
// and an inline attachment provenance inspector.

import { useState, type FormEvent } from "react";

import { SbomAttachmentCard } from "./SbomAttachmentCard";
import {
  clampSbomLimit,
  hasAttachmentScopeAnchor,
  SBOM_ARTIFACT_KIND_OPTIONS,
  SBOM_STATUS_OPTIONS,
  shortDigest,
  statusTone,
  type SbomQueryState,
  type SbomWorkbenchTab,
} from "./sbomTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadSbomAttachmentsPage,
  type SbomAttachmentDetailRow,
  type SbomAttachmentsPageData,
  type SbomSectionPage,
} from "../../api/sbomWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import {
  resolveExactEntityValue,
  StudioEntityPicker,
  type StudioEntityOption,
} from "../../components/studio/StudioEntityPicker";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

interface SbomAttachmentsTabProps {
  readonly client: EshuApiClient | undefined;
  readonly inRouter: boolean;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly onPivot: (tab: SbomWorkbenchTab, patch: Readonly<Record<string, string | null>>) => void;
  readonly query: SbomQueryState;
  readonly repoOptions?: readonly StudioEntityOption[];
  readonly serviceOptions?: readonly StudioEntityOption[];
}

interface ExplorerDraft {
  readonly artifactKind: string;
  readonly attachmentStatus: string;
  readonly documentDigest: string;
  readonly documentId: string;
  readonly limit: string;
  readonly repositoryId: string;
  readonly serviceId: string;
  readonly subjectDigest: string;
  readonly syncedKey: string;
  readonly workloadId: string;
}

function draftFromQuery(query: SbomQueryState, syncedKey: string): ExplorerDraft {
  return {
    syncedKey,
    subjectDigest: query.subjectDigest,
    documentId: query.documentId,
    documentDigest: query.documentDigest,
    repositoryId: query.repositoryId,
    workloadId: query.workloadId,
    serviceId: query.serviceId,
    attachmentStatus: query.attachmentStatus,
    artifactKind: query.artifactKind,
    limit: query.limit,
  };
}

export default function SbomAttachmentsTab({
  client,
  inRouter,
  onPatchQuery,
  onPivot,
  query,
  repoOptions = [],
  serviceOptions = [],
}: SbomAttachmentsTabProps): React.JSX.Element {
  const scopeKey = [
    query.subjectDigest,
    query.documentId,
    query.documentDigest,
    query.repositoryId,
    query.workloadId,
    query.serviceId,
    query.attachmentStatus,
    query.artifactKind,
    query.limit,
  ].join("|");

  const [draft, setDraft] = useState<ExplorerDraft>(() => draftFromQuery(query, scopeKey));
  if (draft.syncedKey !== scopeKey) setDraft(draftFromQuery(query, scopeKey));
  const [repoQuery, setRepoQuery] = useState("");
  const [serviceQuery, setServiceQuery] = useState("");

  const [pager, setPager] = useState<{
    readonly afterId: string | null;
    readonly nonce: number;
    readonly scope: string;
  }>({ scope: scopeKey, afterId: null, nonce: 0 });
  if (pager.scope !== scopeKey) setPager({ scope: scopeKey, afterId: null, nonce: 0 });
  const activeAfterId = pager.scope === scopeKey ? pager.afterId : null;

  const [accum, setAccum] = useState<{
    readonly rows: readonly SbomAttachmentDetailRow[];
    readonly scope: string;
  }>({ scope: scopeKey, rows: [] });
  if (accum.scope !== scopeKey) setAccum({ scope: scopeKey, rows: [] });

  const [inspectedId, setInspectedId] = useState<string | null>(null);

  const anchored = hasAttachmentScopeAnchor(query);
  const canLoad = client !== undefined && anchored;
  const limit = clampSbomLimit(query.limit, 25, 200);

  const resource = useAsyncResource<SbomSectionPage<SbomAttachmentsPageData>>(
    (signal) =>
      loadSbomAttachmentsPage(
        client!,
        {
          subjectDigest: query.subjectDigest || undefined,
          documentId: query.documentId || undefined,
          documentDigest: query.documentDigest || undefined,
          repositoryId: query.repositoryId || undefined,
          workloadId: query.workloadId || undefined,
          serviceId: query.serviceId || undefined,
          attachmentStatus: query.attachmentStatus || undefined,
          artifactKind: query.artifactKind || undefined,
          limit,
          afterAttachmentId: activeAfterId ?? undefined,
        },
        { signal },
      ),
    [client, scopeKey, activeAfterId, pager.nonce],
    {
      enabled: canLoad,
      initialLoading: canLoad,
      resetDataOnReload: activeAfterId === null,
      fallbackError: "failed to load SBOM attachments",
    },
  );

  const pageRows = resource.data?.data.attachments ?? [];
  const priorRows = accum.scope === scopeKey ? accum.rows : [];
  const rows =
    activeAfterId === null
      ? pageRows
      : [
          ...priorRows,
          ...pageRows.filter((r) => !priorRows.some((p) => p.attachmentId === r.attachmentId)),
        ];

  const inspectedRow = rows.find((row) => row.attachmentId === inspectedId) ?? rows[0] ?? null;

  function onSubmit(event: FormEvent): void {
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
      subject_digest: draft.subjectDigest || null,
      document_id: draft.documentId || null,
      document_digest: draft.documentDigest || null,
      repository_id: resolvedRepo || null,
      workload_id: draft.workloadId || null,
      service_id: resolvedService || null,
      attachment_status: draft.attachmentStatus || null,
      artifact_kind: draft.artifactKind || null,
      limit: draft.limit || "50",
    });
  }

  function onReset(): void {
    setRepoQuery("");
    setServiceQuery("");
    setInspectedId(null);
    onPatchQuery({
      subject_digest: null,
      document_id: null,
      document_digest: null,
      repository_id: null,
      workload_id: null,
      service_id: null,
      attachment_status: null,
      artifact_kind: null,
      limit: "50",
    });
  }

  function onLoadMore(): void {
    const nextAfter = resource.data?.data.nextAfterAttachmentId ?? null;
    if (!nextAfter) return;
    if (nextAfter !== activeAfterId) setAccum({ scope: scopeKey, rows });
    setPager({ scope: scopeKey, afterId: nextAfter, nonce: pager.nonce + 1 });
  }

  return (
    <div className="sbom-tab-body" data-testid="sbom-attachments-tab">
      <form className="sbom-filter-bar" onSubmit={onSubmit}>
        <label>
          <span>Subject digest</span>
          <input
            aria-label="Attachments subject digest"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, subjectDigest: e.target.value })}
            placeholder="sha256:..."
            type="text"
            value={draft.subjectDigest}
          />
        </label>
        <label>
          <span>Document ID</span>
          <input
            aria-label="Attachments document ID"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, documentId: e.target.value })}
            placeholder="doc:checkout-sbom-spdx"
            type="text"
            value={draft.documentId}
          />
        </label>
        <StudioEntityPicker
          allowCustom
          ariaLabel="Attachments repository ID"
          label="Repository"
          onChange={(nextValue) => {
            setRepoQuery("");
            setDraft({ ...draft, repositoryId: nextValue });
          }}
          onQueryChange={setRepoQuery}
          options={repoOptions}
          placeholder="Search repositories…"
          value={draft.repositoryId}
        />
        <StudioEntityPicker
          allowCustom
          ariaLabel="Attachments service ID"
          label="Service"
          onChange={(nextValue) => {
            setServiceQuery("");
            setDraft({ ...draft, serviceId: nextValue });
          }}
          onQueryChange={setServiceQuery}
          options={serviceOptions}
          placeholder="Search services…"
          value={draft.serviceId}
        />
        <label>
          <span>Workload ID</span>
          <input
            aria-label="Attachments workload ID"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, workloadId: e.target.value })}
            placeholder="workload:checkout"
            type="text"
            value={draft.workloadId}
          />
        </label>
        <label>
          <span>Status</span>
          <select
            aria-label="Attachments status filter"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, attachmentStatus: e.target.value })}
            value={draft.attachmentStatus}
          >
            {SBOM_STATUS_OPTIONS.map((opt) => (
              <option key={opt.value || "all"} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </label>
        <label>
          <span>Kind</span>
          <select
            aria-label="Attachments artifact kind filter"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, artifactKind: e.target.value })}
            value={draft.artifactKind}
          >
            {SBOM_ARTIFACT_KIND_OPTIONS.map((opt) => (
              <option key={opt.value || "all"} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </label>
        <div className="sbom-filter-actions">
          <button className="btn-ghost active" type="submit">
            Search attachments
          </button>
          <button className="btn-ghost" onClick={onReset} type="button">
            Reset
          </button>
        </div>
      </form>

      {!anchored ? (
        <div className="sbom-anchor-prompt" data-testid="sbom-attachments-anchor-prompt">
          <span>
            Select a <strong>subject digest</strong>, <strong>document ID</strong>,{" "}
            <strong>document digest</strong>, <strong>repository</strong>, <strong>workload</strong>
            , or <strong>service</strong> above to search SBOM and attestation attachments.
          </span>
          <button className="btn-ghost" onClick={() => onPivot("subjects", {})} type="button">
            Browse subjects
          </button>
        </div>
      ) : (
        <>
          <Panel
            action={
              resource.data?.truth ? <TruthChip level={uiTruth(resource.data.truth.level)} /> : null
            }
            className="flush"
            sub="Verified SBOM and attestation attachments for the active scope"
            title={`${rows.length} attachments`}
          >
            {resource.error !== null ? (
              <div className="sbom-error-pad">
                <div className="sbom-error-bar" role="alert">
                  <span>{resource.error}</span>
                  <button
                    className="btn-ghost"
                    onClick={() =>
                      setPager({ scope: scopeKey, afterId: activeAfterId, nonce: pager.nonce + 1 })
                    }
                    type="button"
                  >
                    Retry
                  </button>
                </div>
              </div>
            ) : null}

            {resource.loading && rows.length === 0 ? (
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Loading attachments…</p>
              </div>
            ) : (
              <div
                aria-label="SBOM attachments table"
                className="table-scroll"
                role="region"
                tabIndex={0}
              >
                <table className="tbl wide sbom-table">
                  <thead>
                    <tr>
                      <th>Attachment / Document</th>
                      <th>Status</th>
                      <th>Kind &amp; Format</th>
                      <th>Subject digest</th>
                      <th>Components</th>
                      <th>Action</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((att) => (
                      <tr
                        className={
                          inspectedRow?.attachmentId === att.attachmentId ? "is-sel" : undefined
                        }
                        key={att.attachmentId}
                      >
                        <td className="t-name">
                          <div className="cell-stack">
                            <span className="mono">{att.attachmentId}</span>
                            {att.documentId ? (
                              <span className="t-mut mono sbom-subcell">{att.documentId}</span>
                            ) : null}
                          </div>
                        </td>
                        <td>
                          <Badge tone={statusTone(att.attachmentStatus)}>
                            {att.attachmentStatus || "unknown"}
                          </Badge>
                        </td>
                        <td>
                          <div className="cell-stack">
                            <Badge tone="neutral">{att.artifactKind || "—"}</Badge>
                            {att.format ? (
                              <span className="t-mut mono sbom-subcell">
                                {att.format}
                                {att.specVersion ? ` ${att.specVersion}` : ""}
                              </span>
                            ) : null}
                          </div>
                        </td>
                        <td className="mono sbom-subcell" title={att.subjectDigest}>
                          {shortDigest(att.subjectDigest) || "—"}
                        </td>
                        <td>
                          <Badge tone="neutral">{att.componentCount}</Badge>
                        </td>
                        <td>
                          <button
                            className="btn-ghost sbom-inspect-btn"
                            onClick={() => setInspectedId(att.attachmentId)}
                            type="button"
                          >
                            Inspect
                          </button>
                        </td>
                      </tr>
                    ))}
                    {rows.length === 0 ? (
                      <tr>
                        <td className="empty" colSpan={6}>
                          No attachments matched this scoped query.
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
            )}

            {resource.data?.data.truncated && resource.data.data.nextAfterAttachmentId !== null ? (
              <div className="pager-row">
                <button
                  className="btn-ghost"
                  disabled={resource.loading}
                  onClick={onLoadMore}
                  type="button"
                >
                  {resource.loading ? "Loading…" : "Load more"}
                </button>
              </div>
            ) : null}
          </Panel>

          {inspectedRow ? (
            <Panel sub={inspectedRow.attachmentId} title="Attachment inspector">
              <SbomAttachmentCard
                att={inspectedRow}
                inRouter={inRouter}
                onBrowseComponents={(digest) => onPivot("components", { subject_digest: digest })}
              />
            </Panel>
          ) : null}
        </>
      )}
    </div>
  );
}
