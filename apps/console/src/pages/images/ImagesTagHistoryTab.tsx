// pages/images/ImagesTagHistoryTab.tsx
// Tab 3 (Tag History) — lazy-loaded GET /api/v0/images/tag-history timeline
// using sealed string next_cursor continuation (works for both unscoped and
// grant-filtered scoped callers), with explicit distinct-digest boundary note.

import { useState, type FormEvent } from "react";

import { ImagesPagerBar, ImagesTruthBar } from "./ImagesShared";
import {
  clampImagesLimit,
  formatImageLabel,
  isValidOciRepoId,
  shortDigest,
  type ImagesQueryState,
  type ImagesWorkbenchTab,
} from "./imagesTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadImageTagHistoryPage,
  type ImageSectionPage,
  type ImageTagHistoryPageData,
} from "../../api/imageWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { fmt } from "../../console/types";
import { useKeysetPager } from "../cloud/useKeysetPager";

export default function ImagesTagHistoryTab({
  client,
  onPatchQuery,
  onPivot,
  query,
  sourceLabel,
}: {
  readonly client?: EshuApiClient;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly onPivot: (
    tab: ImagesWorkbenchTab,
    patch: Readonly<Record<string, string | null>>,
  ) => void;
  readonly query: ImagesQueryState;
  readonly sourceLabel: string;
}): React.JSX.Element {
  const formKey = `${query.repositoryId}|${query.tag}|${query.limit}`;
  const [draft, setDraft] = useState({
    key: formKey,
    repositoryId: query.repositoryId,
    tag: query.tag,
    limit: query.limit,
  });
  if (draft.key !== formKey) {
    setDraft({
      key: formKey,
      repositoryId: query.repositoryId,
      tag: query.tag,
      limit: query.limit,
    });
  }
  const [reloadNonce, setReloadNonce] = useState(0);

  const canLoad = client !== undefined;
  const validAnchor = isValidOciRepoId(query.repositoryId) && query.tag !== "";
  const hasPartialAnchor = query.repositoryId !== "" || query.tag !== "";
  const limit = clampImagesLimit(query.limit, 50, 200);
  const pagerScopeKey = `${query.repositoryId}|${query.tag}|${limit}|${reloadNonce}|${canLoad ? "live" : "none"}`;

  const pager = useKeysetPager<string, ImageSectionPage<ImageTagHistoryPageData>>({
    enabled: canLoad && validAnchor,
    scopeKey: pagerScopeKey,
    load: (cursor, signal) =>
      loadImageTagHistoryPage(
        client!,
        {
          repositoryId: query.repositoryId,
          tag: query.tag,
          limit,
          cursor: cursor ?? undefined,
        },
        { signal },
      ),
    nextCursor: (page) => page.data.nextCursor,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load container image tag history",
    resetDataOnReload: true,
  });

  const page = pager.page;
  const rows = page?.data.history ?? [];
  const showPager = validAnchor && (page !== null || pager.error !== null || pager.pageNumber > 1);

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    onPatchQuery({
      repository_id: draft.repositoryId || null,
      tag: draft.tag || null,
      limit: draft.limit || null,
    });
    setReloadNonce((n) => n + 1);
  }

  return (
    <Panel
      sub="Distinct-digest tag mutation history anchored on first_observed_at via GET /api/v0/images/tag-history"
      title="OCI tag mutation history"
    >
      <div className="images-tab-body" data-testid="images-tag-history-tab">
        <div className="images-boundary">
          <strong>Distinct-digest history</strong>
          <span>
            Observations are keyed by (repository_id, tag, resolved_digest) and ordered by
            first_observed_at; a tag reverting to a prior digest collapses onto its original node.
          </span>
        </div>

        <form className="images-subfilters" onSubmit={submit}>
          <label>
            <span>OCI repository ID</span>
            <input
              aria-label="Tag history repository ID"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, repositoryId: e.target.value }))}
              placeholder="oci-registry://ghcr.io/org/repo"
              value={draft.repositoryId}
            />
          </label>
          <label>
            <span>Tag</span>
            <input
              aria-label="Tag history tag"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, tag: e.target.value }))}
              placeholder="1.4.2"
              value={draft.tag}
            />
          </label>
          <label>
            <span>Limit</span>
            <input
              aria-label="Tag history limit"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, limit: e.target.value }))}
              placeholder="50"
              value={draft.limit}
            />
          </label>
          <div className="images-subfilter-actions">
            <button className="btn-ghost active" disabled={!canLoad || pager.loading} type="submit">
              Load history
            </button>
          </div>
        </form>

        {!validAnchor ? (
          <div className="images-anchor-prompt">
            <span>
              {hasPartialAnchor
                ? "Provide both an oci-registry:// repository_id and a non-empty tag to load tag mutation history."
                : "Select a tagged image from OCI Inventory or enter an oci-registry:// repository_id and tag."}
            </span>
            {sourceLabel === "demo" ? (
              <button
                className="btn-ghost active"
                onClick={() =>
                  onPatchQuery({
                    repository_id: "oci-registry://ghcr.io/sample/checkout-service",
                    tag: "1.4.2",
                  })
                }
                type="button"
              >
                Load demo tag (checkout-service:1.4.2)
              </button>
            ) : null}
          </div>
        ) : (
          <>
            <div className="images-history-meta">
              <ImagesTruthBar truth={page?.truth ?? null} />
              {page?.data.imageRef ? <Badge tone="neutral">{page.data.imageRef}</Badge> : null}
              {page?.data.grantFiltered ? <Badge tone="warn">grant filtered</Badge> : null}
            </div>

            {pager.error ? (
              <div className="images-error-bar" role="alert">
                <span className="src-err">{pager.error}</span>
              </div>
            ) : pager.loading && rows.length === 0 ? (
              <p className="empty">Loading tag history (page {pager.pageNumber})…</p>
            ) : rows.length === 0 ? (
              <p className="empty">No tag observations recorded for this image_ref.</p>
            ) : (
              <div className="table-scroll">
                <table className="tbl wide images-table">
                  <thead>
                    <tr>
                      <th>First observed</th>
                      <th>Resolved digest</th>
                      <th>Previous digest</th>
                      <th>Status</th>
                      <th>Identities</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((row) => (
                      <tr key={`${row.resolvedDigest}|${row.firstObservedAt}`}>
                        <td className="mono images-subcell">{row.firstObservedAt || "—"}</td>
                        <td className="mono images-digest" title={row.resolvedDigest || undefined}>
                          {shortDigest(row.resolvedDigest)}
                        </td>
                        <td
                          className="t-mut mono images-digest"
                          title={row.previousDigest || undefined}
                        >
                          {row.previousDigest ? shortDigest(row.previousDigest) : "initial"}
                        </td>
                        <td>
                          <div className="cell-stack">
                            <Badge tone={row.mutated ? "crit" : "teal"}>
                              {row.mutated ? "mutated" : "initial"}
                            </Badge>
                            {row.identityStrength ? (
                              <small className="t-mut">
                                {formatImageLabel(row.identityStrength)}
                              </small>
                            ) : null}
                          </div>
                        </td>
                        <td>
                          <button
                            className="btn-ghost images-inspect-btn"
                            onClick={() =>
                              onPivot("identities", {
                                digest: row.resolvedDigest,
                                repository_id: null,
                                tag: null,
                                image_ref: null,
                                source_repository_id: null,
                                outcome: null,
                              })
                            }
                            type="button"
                          >
                            View identities
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}

            {page?.data.truncated && page.data.nextCursor === null ? (
              <div className="images-boundary" role="status">
                <strong>Continuation cursor unavailable</strong>
                <span>
                  Additional tag observations exist beyond this page, but this deployment cannot
                  issue a sealed continuation cursor.
                </span>
                {page.truth?.reason ? (
                  <details className="images-reason-details">
                    <summary>Backend truth details</summary>
                    <p>{page.truth.reason}</p>
                  </details>
                ) : null}
              </div>
            ) : null}

            {showPager ? (
              <ImagesPagerBar
                ariaLabel="Tag history pages"
                canNext={pager.canNext}
                canPrev={pager.canPrev}
                error={pager.error}
                loading={pager.loading}
                onNext={pager.next}
                onPrev={pager.prev}
                onRetry={pager.retry}
                summary={
                  page
                    ? `Page ${pager.pageNumber} · ${fmt(rows.length)} observations${page.data.truncated ? " · more available" : ""}`
                    : `Page ${pager.pageNumber}`
                }
              />
            ) : null}
          </>
        )}
      </div>
    </Panel>
  );
}
