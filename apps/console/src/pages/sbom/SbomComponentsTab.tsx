// pages/sbom/SbomComponentsTab.tsx
// Lazy-loaded Tab 3 (SBOM Components) over GET /api/v0/supply-chain/sbom-components
// (sbom_components_current current-state read model, #12782). Supports all 9
// server-side filters, filter-bound opaque cursor pagination, row inspector,
// and cross-tab / /images pivots.

import { useState, type FormEvent } from "react";

import { SbomComponentInspector } from "./SbomComponentInspector";
import {
  clampSbomLimit,
  shortDigest,
  type SbomQueryState,
  type SbomWorkbenchTab,
} from "./sbomTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadSbomComponentsPage,
  type SbomComponentCatalogRow,
  type SbomComponentsPageData,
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

interface SbomComponentsTabProps {
  readonly client: EshuApiClient | undefined;
  readonly inRouter: boolean;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly onPivot: (tab: SbomWorkbenchTab, patch: Readonly<Record<string, string | null>>) => void;
  readonly query: SbomQueryState;
  readonly repoOptions?: readonly StudioEntityOption[];
}

interface CompDraft {
  readonly ecosystem: string;
  readonly license: string;
  readonly limit: string;
  readonly packageName: string;
  readonly purl: string;
  readonly repositoryId: string;
  readonly subjectDigest: string;
  readonly syncedKey: string;
  readonly version: string;
}

function draftFromQuery(query: SbomQueryState, syncedKey: string): CompDraft {
  return {
    syncedKey,
    packageName: query.packageName,
    ecosystem: query.ecosystem,
    version: query.version,
    license: query.license,
    purl: query.purl,
    subjectDigest: query.subjectDigest,
    repositoryId: query.repositoryId,
    limit: query.limit,
  };
}

export default function SbomComponentsTab({
  client,
  inRouter,
  onPatchQuery,
  onPivot,
  query,
  repoOptions = [],
}: SbomComponentsTabProps): React.JSX.Element {
  const scopeKey = [
    query.packageName,
    query.ecosystem,
    query.version,
    query.license,
    query.purl,
    query.subjectDigest,
    query.repositoryId,
    query.workloadId,
    query.scopeId,
    query.limit,
  ].join("|");

  const [draft, setDraft] = useState<CompDraft>(() => draftFromQuery(query, scopeKey));
  if (draft.syncedKey !== scopeKey) setDraft(draftFromQuery(query, scopeKey));
  const [repoQuery, setRepoQuery] = useState("");

  const [cursorState, setCursorState] = useState<{
    readonly cursor: string | null;
    readonly nonce: number;
    readonly pageNum: number;
    readonly scope: string;
  }>({ scope: scopeKey, cursor: null, pageNum: 1, nonce: 0 });
  if (cursorState.scope !== scopeKey) {
    setCursorState({ scope: scopeKey, cursor: null, pageNum: 1, nonce: 0 });
  }
  const activeCursor = cursorState.scope === scopeKey ? cursorState.cursor : null;
  const pageNum = cursorState.scope === scopeKey ? cursorState.pageNum : 1;

  const [selectedKey, setSelectedKey] = useState<string | null>(null);

  const canLoad = client !== undefined;
  const limit = clampSbomLimit(query.limit, 50, 200);

  const resource = useAsyncResource<SbomSectionPage<SbomComponentsPageData>>(
    (signal) =>
      loadSbomComponentsPage(
        client!,
        {
          packageName: query.packageName || undefined,
          ecosystem: query.ecosystem || undefined,
          version: query.version || undefined,
          license: query.license || undefined,
          purl: query.purl || undefined,
          subjectDigest: query.subjectDigest || undefined,
          repositoryId: query.repositoryId || undefined,
          workloadId: query.workloadId || undefined,
          scopeId: query.scopeId || undefined,
          limit,
          cursor: activeCursor ?? undefined,
        },
        { signal },
      ),
    [client, scopeKey, activeCursor, cursorState.nonce],
    {
      enabled: canLoad,
      initialLoading: canLoad,
      resetDataOnReload: true,
      fallbackError: "failed to load SBOM components",
    },
  );

  const components = resource.data?.data.components ?? [];
  const truncated = resource.data?.data.truncated === true;
  const nextCursor = resource.data?.data.nextCursor ?? null;
  const rowKey = (c: SbomComponentCatalogRow) => `${c.scopeId}|${c.documentId}|${c.componentKey}`;
  const inspected = components.find((c) => rowKey(c) === selectedKey) ?? null;

  function onSubmit(event: FormEvent): void {
    event.preventDefault();
    setSelectedKey(null);
    const resolvedRepo = resolveExactEntityValue(
      repoQuery.trim() || draft.repositoryId.trim(),
      repoOptions,
    );
    onPatchQuery({
      package_name: draft.packageName || null,
      ecosystem: draft.ecosystem || null,
      version: draft.version || null,
      license: draft.license || null,
      purl: draft.purl || null,
      subject_digest: draft.subjectDigest || null,
      repository_id: resolvedRepo || null,
      limit: draft.limit || "50",
    });
  }

  function onReset(): void {
    setRepoQuery("");
    setSelectedKey(null);
    onPatchQuery({
      package_name: null,
      ecosystem: null,
      version: null,
      license: null,
      purl: null,
      subject_digest: null,
      repository_id: null,
      workload_id: null,
      scope_id: null,
      limit: "50",
    });
  }

  return (
    <div className="sbom-tab-body" data-testid="sbom-components-tab">
      <form className="sbom-filter-bar" onSubmit={onSubmit}>
        <label>
          <span>Package</span>
          <input
            aria-label="Component package name"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, packageName: e.target.value })}
            placeholder="openssl"
            type="text"
            value={draft.packageName}
          />
        </label>
        <label>
          <span>Ecosystem</span>
          <input
            aria-label="Component ecosystem"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, ecosystem: e.target.value })}
            placeholder="npm, golang, apk"
            type="text"
            value={draft.ecosystem}
          />
        </label>
        <label>
          <span>Version</span>
          <input
            aria-label="Component version"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, version: e.target.value })}
            placeholder="1.0.0"
            type="text"
            value={draft.version}
          />
        </label>
        <label>
          <span>License</span>
          <input
            aria-label="Component license"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, license: e.target.value })}
            placeholder="Apache-2.0, MIT"
            type="text"
            value={draft.license}
          />
        </label>
        <label>
          <span>PURL</span>
          <input
            aria-label="Component PURL"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, purl: e.target.value })}
            placeholder="pkg:npm/sample-lib@1.0.0"
            type="text"
            value={draft.purl}
          />
        </label>
        <label>
          <span>Subject digest</span>
          <input
            aria-label="Component subject digest"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, subjectDigest: e.target.value })}
            placeholder="sha256:..."
            type="text"
            value={draft.subjectDigest}
          />
        </label>
        <StudioEntityPicker
          allowCustom
          ariaLabel="Component repository ID"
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
        <label>
          <span>Page size</span>
          <select
            aria-label="Components page size"
            className="popover-input"
            onChange={(e) => setDraft({ ...draft, limit: e.target.value })}
            value={draft.limit}
          >
            <option value="25">25</option>
            <option value="50">50</option>
            <option value="100">100</option>
          </select>
        </label>
        <div className="sbom-filter-actions">
          <button className="btn-ghost active" type="submit">
            Apply
          </button>
          <button className="btn-ghost" onClick={onReset} type="button">
            Reset
          </button>
        </div>
      </form>

      <Panel
        action={
          resource.data?.truth ? <TruthChip level={uiTruth(resource.data.truth.level)} /> : null
        }
        className="flush"
        sub="Indexed SBOM package components across repositories and images"
        title={`${components.length} components (page ${pageNum})`}
      >
        {resource.error !== null ? (
          <div className="sbom-error-pad">
            <div className="sbom-error-bar" role="alert">
              <span>{resource.error}</span>
              <button
                className="btn-ghost"
                onClick={() =>
                  setCursorState({
                    scope: scopeKey,
                    cursor: activeCursor,
                    pageNum,
                    nonce: cursorState.nonce + 1,
                  })
                }
                type="button"
              >
                Retry
              </button>
            </div>
          </div>
        ) : null}

        {resource.loading && components.length === 0 && resource.error === null ? (
          <div className="conn-state compact" role="status">
            <div aria-hidden className="conn-spinner" />
            <p>Loading SBOM components…</p>
          </div>
        ) : (
          <div
            aria-label="SBOM components table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl wide sbom-table">
              <thead>
                <tr>
                  <th>Package</th>
                  <th>Ecosystem</th>
                  <th>Licenses</th>
                  <th>PURL / CPE</th>
                  <th>Subject / Document</th>
                  <th>Action</th>
                </tr>
              </thead>
              <tbody>
                {components.map((comp) => {
                  const key = rowKey(comp);
                  return (
                    <tr className={selectedKey === key ? "is-sel" : undefined} key={key}>
                      <td className="t-name">
                        <div className="cell-stack">
                          <span className="mono">
                            {comp.packageName || comp.componentKey}
                            {comp.version ? `@${comp.version}` : ""}
                          </span>
                          {comp.supplierName ? (
                            <span className="t-mut sbom-subcell">{comp.supplierName}</span>
                          ) : null}
                        </div>
                      </td>
                      <td>
                        <Badge tone="neutral">{comp.ecosystem || "—"}</Badge>
                      </td>
                      <td>
                        <div className="row sbom-badge-row">
                          {comp.licenses.length > 0 ? (
                            comp.licenses.map((lic) => (
                              <Badge key={lic} tone="teal">
                                {lic}
                              </Badge>
                            ))
                          ) : (
                            <span className="t-mut">—</span>
                          )}
                        </div>
                      </td>
                      <td className="mono sbom-subcell">{comp.purl || comp.cpe || "—"}</td>
                      <td>
                        <div className="cell-stack">
                          <span className="mono sbom-subcell" title={comp.subjectDigest}>
                            {comp.subjectDigest ? shortDigest(comp.subjectDigest) : "—"}
                          </span>
                          <span className="t-mut mono sbom-subcell">{comp.documentId}</span>
                        </div>
                      </td>
                      <td>
                        <button
                          className="btn-ghost sbom-inspect-btn"
                          onClick={() => setSelectedKey(key)}
                          type="button"
                        >
                          Inspect
                        </button>
                      </td>
                    </tr>
                  );
                })}
                {components.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={6}>
                      No SBOM components matched the active filters.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        )}

        {truncated || pageNum > 1 ? (
          <div className="pager-row">
            <span className="t-mut sbom-subcell">
              Page {pageNum}
              {truncated ? " · more components available" : ""}
            </span>
            <button
              className="btn-ghost"
              disabled={pageNum <= 1 || resource.loading}
              onClick={() =>
                setCursorState({
                  scope: scopeKey,
                  cursor: null,
                  pageNum: 1,
                  nonce: cursorState.nonce,
                })
              }
              type="button"
            >
              First page
            </button>
            <button
              className="btn-ghost"
              disabled={!truncated || nextCursor === null || resource.loading}
              onClick={() => {
                if (nextCursor !== null) {
                  setCursorState({
                    scope: scopeKey,
                    cursor: nextCursor,
                    pageNum: pageNum + 1,
                    nonce: cursorState.nonce,
                  });
                }
              }}
              type="button"
            >
              Next page
            </button>
          </div>
        ) : null}
      </Panel>

      {inspected ? (
        <SbomComponentInspector inRouter={inRouter} inspected={inspected} onPivot={onPivot} />
      ) : null}
    </div>
  );
}
