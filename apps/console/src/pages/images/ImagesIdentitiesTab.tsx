// pages/images/ImagesIdentitiesTab.tsx
// Tab 2 (Reducer Identities) — composes ImagesIdentitiesSummaryPanel with the
// keyset-paged identity facts table (after_identity_id), source-bridge
// diagnostics, and row inspector with clickable service links.

import { useState, type FormEvent } from "react";

import { ImagesIdentitiesSummaryPanel } from "./ImagesIdentitiesSummaryPanel";
import { ImagesIdentityInspector } from "./ImagesIdentityInspector";
import { ImagesPagerBar, ImagesTokenList, ImagesTruthBar } from "./ImagesShared";
import {
  clampImagesLimit,
  formatImageLabel,
  hasIdentityScopeAnchor,
  identityBadgeTone,
  shortDigest,
  type ImagesQueryState,
  type ImagesWorkbenchTab,
} from "./imagesTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadImageIdentitiesPage,
  type ImageIdentitiesPageData,
  type ImageIdentityRow,
  type ImageSectionPage,
} from "../../api/imageWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { fmt } from "../../console/types";
import { useKeysetPager } from "../cloud/useKeysetPager";

export default function ImagesIdentitiesTab({
  client,
  onPatchQuery,
  onPivot,
  query,
}: {
  readonly client?: EshuApiClient;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly onPivot: (
    tab: ImagesWorkbenchTab,
    patch: Readonly<Record<string, string | null>>,
  ) => void;
  readonly query: ImagesQueryState;
}): React.JSX.Element {
  const filterKey = `${query.digest}|${query.imageRef}|${query.repositoryId}|${query.sourceRepositoryId}|${query.outcome}`;
  const [draft, setDraft] = useState({
    key: filterKey,
    digest: query.digest,
    imageRef: query.imageRef,
    repositoryId: query.repositoryId,
    sourceRepositoryId: query.sourceRepositoryId,
    outcome: query.outcome,
  });
  if (draft.key !== filterKey) {
    setDraft({
      key: filterKey,
      digest: query.digest,
      imageRef: query.imageRef,
      repositoryId: query.repositoryId,
      sourceRepositoryId: query.sourceRepositoryId,
      outcome: query.outcome,
    });
  }

  const canLoad = client !== undefined;
  const scopeFilter = {
    digest: query.digest || undefined,
    imageRef: query.imageRef || undefined,
    repositoryId: query.repositoryId || undefined,
    sourceRepositoryId: query.sourceRepositoryId || undefined,
    outcome: query.outcome || undefined,
  };

  const hasAnchor = hasIdentityScopeAnchor(query);
  const limit = clampImagesLimit(query.limit, 25, 200);
  const pagerScopeKey = `${filterKey}|${limit}|${canLoad ? "live" : "none"}`;
  const pager = useKeysetPager<string, ImageSectionPage<ImageIdentitiesPageData>>({
    enabled: canLoad && hasAnchor,
    scopeKey: pagerScopeKey,
    load: (cursor, signal) =>
      loadImageIdentitiesPage(
        client!,
        { ...scopeFilter, limit, afterIdentityId: cursor ?? undefined },
        { signal },
      ),
    nextCursor: (page) => page.data.nextCursor,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load container image identities",
    resetDataOnReload: true,
  });

  const selectionScope = `${pagerScopeKey}|${pager.pageNumber}`;
  const [selected, setSelected] = useState<{
    readonly id: string;
    readonly scope: string;
  } | null>(null);
  if (selected !== null && selected.scope !== selectionScope) setSelected(null);
  const activeId = selected !== null && selected.scope === selectionScope ? selected.id : null;

  const listPage = pager.page;
  const rows = listPage?.data.identities ?? [];
  const selectedRow: ImageIdentityRow | null =
    activeId !== null ? (rows.find((r) => r.identityId === activeId) ?? null) : null;
  const sourceBridge = listPage?.data.sourceBridge ?? null;
  const showPager =
    hasAnchor && (listPage !== null || pager.error !== null || pager.pageNumber > 1);

  function applyFilters(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    onPatchQuery({
      digest: draft.digest || null,
      image_ref: draft.imageRef || null,
      repository_id: draft.repositoryId || null,
      source_repository_id: draft.sourceRepositoryId || null,
      outcome: draft.outcome || null,
    });
  }

  return (
    <div className="images-identities-stack" data-testid="images-identities-tab">
      <ImagesIdentitiesSummaryPanel
        client={client}
        filterKey={filterKey}
        onPatchQuery={onPatchQuery}
        query={query}
        scopeFilter={scopeFilter}
      />

      <Panel
        sub="Bounded reducer identity facts with source revision provenance, services, workloads, and keyset paging"
        title="Container image identities"
      >
        <div className="images-tab-body">
          {hasAnchor ? <ImagesTruthBar truth={listPage?.truth ?? null} /> : null}

          <form className="images-subfilters" onSubmit={applyFilters}>
            <label>
              <span>Outcome</span>
              <select
                aria-label="Identity outcome"
                className="popover-input"
                onChange={(e) => setDraft((d) => ({ ...d, outcome: e.target.value }))}
                value={draft.outcome}
              >
                <option value="">Any outcome</option>
                <option value="exact_digest">exact digest</option>
                <option value="tag_resolved">tag resolved</option>
              </select>
            </label>
            <label>
              <span>OCI repository ID</span>
              <input
                aria-label="Identity OCI repository ID"
                className="popover-input mono"
                onChange={(e) => setDraft((d) => ({ ...d, repositoryId: e.target.value }))}
                placeholder="oci-registry://..."
                value={draft.repositoryId}
              />
            </label>
            <label>
              <span>Source repository ID</span>
              <input
                aria-label="Source repository ID"
                className="popover-input mono"
                onChange={(e) => setDraft((d) => ({ ...d, sourceRepositoryId: e.target.value }))}
                placeholder="repository:checkout-service"
                value={draft.sourceRepositoryId}
              />
            </label>
            <label>
              <span>Digest</span>
              <input
                aria-label="Identity digest"
                className="popover-input mono"
                onChange={(e) => setDraft((d) => ({ ...d, digest: e.target.value }))}
                placeholder="sha256:..."
                value={draft.digest}
              />
            </label>
            <label>
              <span>Image ref</span>
              <input
                aria-label="Image ref"
                className="popover-input mono"
                onChange={(e) => setDraft((d) => ({ ...d, imageRef: e.target.value }))}
                placeholder="ghcr.io/sample/app:1.0"
                value={draft.imageRef}
              />
            </label>
            <div className="images-subfilter-actions">
              <button
                className="btn-ghost active"
                disabled={!canLoad || pager.loading}
                type="submit"
              >
                Filter
              </button>
              {hasAnchor ? (
                <button
                  className="btn-ghost"
                  onClick={() =>
                    onPatchQuery({
                      digest: null,
                      image_ref: null,
                      repository_id: null,
                      source_repository_id: null,
                      outcome: null,
                    })
                  }
                  type="button"
                >
                  Clear
                </button>
              ) : null}
            </div>
          </form>

          {sourceBridge ? (
            <div className="images-bridge-card" data-testid="images-source-bridge">
              <strong>Source bridge · {sourceBridge.sourceRepositoryId}</strong>
              {sourceBridge.imageRepositoryIds.length > 0 ? (
                <ImagesTokenList raw values={sourceBridge.imageRepositoryIds} />
              ) : null}
              {sourceBridge.warnings.length > 0 ? (
                <ImagesTokenList values={sourceBridge.warnings} />
              ) : null}
              {sourceBridge.missingEvidence.length > 0 ? (
                <ImagesTokenList values={sourceBridge.missingEvidence} />
              ) : null}
            </div>
          ) : null}

          {!hasAnchor ? (
            <div className="images-anchor-prompt">
              <span>
                Select an outcome, OCI repository, source repository, digest, or image ref to list
                individual identity facts.
              </span>
              <div className="images-subfilter-actions">
                <button
                  className="btn-ghost active"
                  onClick={() => onPatchQuery({ outcome: "exact_digest" })}
                  type="button"
                >
                  Exact digest identities
                </button>
                <button
                  className="btn-ghost"
                  onClick={() => onPatchQuery({ outcome: "tag_resolved" })}
                  type="button"
                >
                  Tag-resolved identities
                </button>
              </div>
            </div>
          ) : pager.error ? (
            <div className="images-error-bar" role="alert">
              <span className="src-err">{pager.error}</span>
            </div>
          ) : pager.loading && rows.length === 0 ? (
            <p className="empty">Loading container image identities (page {pager.pageNumber})…</p>
          ) : rows.length === 0 ? (
            <p className="empty">No container image identities match the active filters.</p>
          ) : (
            <div className="table-scroll">
              <table className="tbl wide images-table">
                <thead>
                  <tr>
                    <th>Image ref &amp; digest</th>
                    <th>Outcome / strength</th>
                    <th>Source revision</th>
                    <th>Services &amp; workloads</th>
                    <th>Inspect</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => {
                    const isSelected = activeId === row.identityId;
                    return (
                      <tr
                        className={isSelected ? "images-row selected" : "images-row"}
                        key={row.identityId}
                      >
                        <td>
                          <div className="cell-stack">
                            <span className="t-name mono">
                              {row.imageRef || row.repositoryId || row.identityId}
                            </span>
                            <small className="t-mut mono" title={row.digest || undefined}>
                              {shortDigest(row.digest)}
                            </small>
                          </div>
                        </td>
                        <td>
                          <div className="cell-stack">
                            <Badge tone={identityBadgeTone(row.outcome)}>
                              {formatImageLabel(row.outcome || "unknown")}
                            </Badge>
                            {row.identityStrength ? (
                              <small className="t-mut">
                                {formatImageLabel(row.identityStrength)}
                              </small>
                            ) : null}
                          </div>
                        </td>
                        <td>
                          <div className="cell-stack">
                            <span className="mono">{row.sourceRevision || "—"}</span>
                            {row.sourceRevisionProvenance ? (
                              <small className="t-mut">
                                {formatImageLabel(row.sourceRevisionProvenance)}
                              </small>
                            ) : null}
                          </div>
                        </td>
                        <td>
                          <ImagesTokenList
                            raw
                            values={row.serviceIds.length > 0 ? row.serviceIds : row.workloadIds}
                          />
                        </td>
                        <td>
                          <button
                            aria-pressed={isSelected}
                            className="btn-ghost images-inspect-btn"
                            onClick={() =>
                              setSelected(
                                isSelected ? null : { id: row.identityId, scope: selectionScope },
                              )
                            }
                            type="button"
                          >
                            {isSelected ? "Hide" : "Inspect"}
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {selectedRow ? (
            <ImagesIdentityInspector
              onClose={() => setSelected(null)}
              onPivot={onPivot}
              row={selectedRow}
            />
          ) : null}

          {showPager ? (
            <ImagesPagerBar
              ariaLabel="Container image identities pages"
              canNext={pager.canNext}
              canPrev={pager.canPrev}
              error={pager.error}
              loading={pager.loading}
              onNext={pager.next}
              onPrev={pager.prev}
              onRetry={pager.retry}
              summary={
                listPage
                  ? `Page ${pager.pageNumber} · ${fmt(rows.length)} rows${listPage.data.truncated ? " · more available" : ""}`
                  : `Page ${pager.pageNumber}`
              }
            />
          ) : null}
        </div>
      </Panel>
    </div>
  );
}
