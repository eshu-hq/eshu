// pages/images/ImagesInventoryTab.tsx
// Tab 1 (OCI Inventory) — GET /api/v0/images browser preserving route-catalog
// selectors (.table-scroll .tbl.wide tbody .t-name, exact empty text, no
// fabricated deploying-workloads column) with server filters, offset paging,
// row inspector, and cross-tab pivots to Tag History and Reducer Identities.

import { useMemo, useState, type FormEvent } from "react";

import { ImagesInspectorShell } from "./ImagesShared";
import {
  fmtBytes,
  isValidOciRepoId,
  shortDigest,
  type ImagesQueryState,
  type ImagesWorkbenchTab,
} from "./imagesTabState";
import type { ImageRow } from "../../api/imageInventory";
import type { ImageSectionPage, ImagesListPageData } from "../../api/imageWorkbench";
import { Badge, FreshDot, Panel, TruthChip } from "../../components/atoms";
import {
  resolveExactEntityValue,
  StudioEntityPicker,
  type StudioEntityOption,
} from "../../components/studio/StudioEntityPicker";
import { uiFresh, uiTruth } from "../../console/types";

export function ImagesInventoryTab({
  canLoad,
  error,
  limit,
  loading,
  offset,
  onNext,
  onPatchQuery,
  onPivot,
  onPrev,
  onRetry,
  page,
  query,
  sourceLabel,
}: {
  readonly canLoad: boolean;
  readonly error: string | null;
  readonly limit: number;
  readonly loading: boolean;
  readonly offset: number;
  readonly onNext: (nextOffset: number) => void;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly onPivot: (
    tab: ImagesWorkbenchTab,
    patch: Readonly<Record<string, string | null>>,
  ) => void;
  readonly onPrev: () => void;
  readonly onRetry: () => void;
  readonly page: ImageSectionPage<ImagesListPageData> | null;
  readonly query: ImagesQueryState;
  readonly sourceLabel: string;
}): React.JSX.Element {
  const filterKey = `${query.repositoryId}|${query.tag}|${query.digest}`;
  const [draft, setDraft] = useState({
    key: filterKey,
    repositoryId: query.repositoryId,
    tag: query.tag,
    digest: query.digest,
  });
  if (draft.key !== filterKey) {
    setDraft({
      key: filterKey,
      repositoryId: query.repositoryId,
      tag: query.tag,
      digest: query.digest,
    });
  }
  const [q, setQ] = useState("");
  const [repoQuery, setRepoQuery] = useState("");

  const selectionScope = `${filterKey}|${offset}|${limit}`;
  const [selected, setSelected] = useState<{
    readonly id: string;
    readonly scope: string;
  } | null>(null);
  if (selected !== null && selected.scope !== selectionScope) setSelected(null);
  const activeId = selected !== null && selected.scope === selectionScope ? selected.id : null;

  const images = page?.data.images ?? null;
  const ociRepoOptions = useMemo<readonly StudioEntityOption[]>(() => {
    const seen = new Set<string>();
    const options: StudioEntityOption[] = [];
    for (const img of images ?? []) {
      const id = img.repositoryId.trim();
      if (!id || seen.has(id)) continue;
      seen.add(id);
      options.push({
        badge: img.registry || undefined,
        keywords: [id, img.registry, img.repository, img.name].filter(Boolean),
        label: img.repository || img.name || id,
        subtitle: id,
        value: id,
      });
    }
    return options.sort((a, b) => a.label.localeCompare(b.label));
  }, [images]);
  const truth = page?.truth ?? null;
  const nextOffset = page?.data.nextOffset ?? null;
  const rows = (images ?? []).filter((r) => {
    if (q === "") return true;
    const hay = `${r.name} ${r.repository} ${r.registry} ${r.tag} ${r.digest}`.toLowerCase();
    return hay.includes(q.toLowerCase());
  });
  const selectedRow: ImageRow | null =
    activeId !== null ? (rows.find((r) => r.id === activeId) ?? null) : null;
  const hasServerFilters = Boolean(query.repositoryId || query.tag || query.digest);

  const sub =
    loading && images === null
      ? "loading…"
      : error !== null
        ? "unavailable"
        : `${sourceLabel} · ${rows.length} shown`;

  function applyFilters(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const resolvedRepo = resolveExactEntityValue(
      repoQuery.trim() || draft.repositoryId.trim(),
      ociRepoOptions,
    );
    onPatchQuery({
      repository_id: resolvedRepo || null,
      tag: draft.tag || null,
      digest: draft.digest || null,
    });
  }

  return (
    <Panel
      action={
        <div className="panel-action-stack">
          {truth?.level ? <TruthChip level={uiTruth(truth.level)} /> : null}
          {truth?.freshness.state ? <FreshDot state={uiFresh(truth.freshness.state)} /> : null}
          <div className="searchbox compact">
            <input
              aria-label="Filter loaded images"
              onChange={(e) => setQ(e.target.value)}
              placeholder="Filter this page…"
              value={q}
            />
          </div>
        </div>
      }
      className="flush"
      sub={sub}
      title="Image inventory"
    >
      <form className="images-subfilters images-subfilters-pad" onSubmit={applyFilters}>
        <StudioEntityPicker
          allowCustom
          ariaLabel="OCI repository ID"
          label="OCI repository"
          onChange={(nextValue) => {
            setRepoQuery("");
            setDraft((d) => ({ ...d, repositoryId: nextValue }));
          }}
          onQueryChange={setRepoQuery}
          options={ociRepoOptions}
          placeholder="Search OCI repos or oci-registry://…"
          value={draft.repositoryId}
        />
        <label>
          <span>Tag</span>
          <input
            aria-label="Image tag"
            className="popover-input mono"
            onChange={(e) => setDraft((d) => ({ ...d, tag: e.target.value }))}
            placeholder="exact tag (e.g. 1.4.2)"
            value={draft.tag}
          />
        </label>
        <label>
          <span>Digest</span>
          <input
            aria-label="Image digest"
            className="popover-input mono"
            onChange={(e) => setDraft((d) => ({ ...d, digest: e.target.value }))}
            placeholder="sha256:..."
            value={draft.digest}
          />
        </label>
        <div className="images-subfilter-actions">
          <button className="btn-ghost active" disabled={!canLoad || loading} type="submit">
            Filter
          </button>
          {hasServerFilters ? (
            <button
              className="btn-ghost"
              onClick={() => {
                setRepoQuery("");
                onPatchQuery({ repository_id: null, tag: null, digest: null });
              }}
              type="button"
            >
              Clear
            </button>
          ) : null}
        </div>
      </form>

      {!canLoad ? (
        <p className="empty">No container images from this source.</p>
      ) : loading && images === null ? (
        <div className="conn-state compact">
          <div aria-hidden className="conn-spinner" />
          <p>Loading container images…</p>
        </div>
      ) : error !== null ? (
        <div className="images-error-pad">
          <div className="images-error-bar" role="alert">
            <span>
              Container image inventory unavailable from this source.{" "}
              <span className="mono">{error}</span>
            </span>
            <button className="btn-ghost" disabled={loading} onClick={onRetry} type="button">
              Retry
            </button>
          </div>
        </div>
      ) : (
        <>
          <div
            aria-label="Container images table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl wide images-table">
              <thead>
                <tr>
                  <th>Repository</th>
                  <th>Tag</th>
                  <th>Digest</th>
                  <th>Media type</th>
                  <th>Size</th>
                  <th>Inspect</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => {
                  const isSelected = activeId === r.id;
                  return (
                    <tr className={isSelected ? "images-row selected" : "images-row"} key={r.id}>
                      <td className="t-name">
                        {r.repository || r.name || "—"}
                        {r.registry ? (
                          <div className="t-mut mono images-subcell">{r.registry}</div>
                        ) : null}
                      </td>
                      <td>
                        {r.tag ? (
                          <Badge tone="teal">{r.tag}</Badge>
                        ) : (
                          <span className="t-mut">—</span>
                        )}
                      </td>
                      <td className="t-mut mono images-digest" title={r.digest || undefined}>
                        {shortDigest(r.digest)}
                      </td>
                      <td className="t-mut mono images-subcell">
                        {r.mediaType || r.artifactType || "—"}
                      </td>
                      <td className="images-size-cell">{fmtBytes(r.sizeBytes)}</td>
                      <td>
                        <button
                          aria-pressed={isSelected}
                          className="btn-ghost images-inspect-btn"
                          onClick={() =>
                            setSelected(isSelected ? null : { id: r.id, scope: selectionScope })
                          }
                          type="button"
                        >
                          {isSelected ? "Hide" : "Inspect"}
                        </button>
                      </td>
                    </tr>
                  );
                })}
                {rows.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={6}>
                      {q !== "" || hasServerFilters
                        ? "No images match this filter."
                        : "No container images from this source."}
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>

          {selectedRow ? (
            <div className="images-inspector-pad">
              <ImagesInspectorShell
                actions={
                  <>
                    {isValidOciRepoId(selectedRow.repositoryId) && selectedRow.tag !== "" ? (
                      <button
                        className="btn-ghost"
                        onClick={() =>
                          onPivot("tag-history", {
                            repository_id: selectedRow.repositoryId,
                            tag: selectedRow.tag,
                            digest: null,
                            image_ref: null,
                            source_repository_id: null,
                            outcome: null,
                          })
                        }
                        type="button"
                      >
                        View tag history
                      </button>
                    ) : null}
                    {selectedRow.digest || selectedRow.repositoryId ? (
                      <button
                        className="btn-ghost"
                        onClick={() =>
                          onPivot("identities", {
                            digest: selectedRow.digest || null,
                            repository_id: selectedRow.digest ? null : selectedRow.repositoryId,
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
                    ) : null}
                  </>
                }
                kicker="OCI image node detail"
                onClose={() => setSelected(null)}
                testId="images-inventory-inspector"
                title={selectedRow.repository || selectedRow.name || selectedRow.id}
              >
                <div>
                  <dt>Digest</dt>
                  <dd className="mono">{selectedRow.digest || "—"}</dd>
                </div>
                <div>
                  <dt>OCI repository ID</dt>
                  <dd className="mono">{selectedRow.repositoryId || "—"}</dd>
                </div>
                <div>
                  <dt>Config digest</dt>
                  <dd className="mono">{selectedRow.configDigest || "—"}</dd>
                </div>
                <div>
                  <dt>Media / artifact type</dt>
                  <dd className="mono">
                    {[selectedRow.mediaType, selectedRow.artifactType]
                      .filter(Boolean)
                      .join(" · ") || "—"}
                  </dd>
                </div>
                <div>
                  <dt>Size</dt>
                  <dd>{fmtBytes(selectedRow.sizeBytes)}</dd>
                </div>
                <div>
                  <dt>Source system</dt>
                  <dd className="mono">{selectedRow.sourceSystem || "—"}</dd>
                </div>
              </ImagesInspectorShell>
            </div>
          ) : null}

          <div className="pager-row">
            <span className="t-mut images-pager-count">
              rows {images && images.length > 0 ? offset + 1 : 0}–{offset + (images?.length ?? 0)}
            </span>
            <button
              className="btn-ghost"
              disabled={loading || offset === 0}
              onClick={onPrev}
              type="button"
            >
              ← Prev
            </button>
            <button
              className="btn-ghost"
              disabled={loading || nextOffset === null}
              onClick={() => {
                if (nextOffset !== null) onNext(nextOffset);
              }}
              type="button"
            >
              Next →
            </button>
          </div>
        </>
      )}
    </Panel>
  );
}
