// pages/secretsIam/SecretsIamAccessPathsTab.tsx
// Tab 3 (Secret access paths) — lazy-loaded keyset-paged table with Go
// server-side filters (chain_id, vault_mount_join_key, path_id), row
// inspector, and 1-click pivot back to Trust chains.

import { useState, type FormEvent } from "react";

import {
  SecretsIamInspectorShell,
  SecretsIamKeysetPager,
  SecretsIamTokenList,
  SecretsIamTruthBar,
} from "./SecretsIamShared";
import {
  clampLimitNumber,
  formatSecretsLabel,
  shortSecretsValue,
  stateBadgeTone,
  type SecretsIamQueryState,
  type SecretsIamTab,
} from "./secretsIamTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadSecretsIamSecretAccessPathsPage,
  type SecretsIamSecretAccessPath,
  type SecretsIamSecretAccessPaths,
  type SecretsIamSectionPage,
} from "../../api/secretsIam";
import { Badge, Panel } from "../../components/atoms";
import { useKeysetPager } from "../cloud/useKeysetPager";

export default function SecretsIamAccessPathsTab({
  client,
  onPatchQuery,
  onPivot,
  query,
  reloadNonce,
}: {
  readonly client?: EshuApiClient;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly onPivot: (tab: SecretsIamTab, patch: Readonly<Record<string, string | null>>) => void;
  readonly query: SecretsIamQueryState;
  readonly reloadNonce: number;
}): React.JSX.Element {
  const filterKey = `${query.chainId}|${query.vaultMountJoinKey}|${query.pathId}`;
  const [draft, setDraft] = useState({
    key: filterKey,
    chainId: query.chainId,
    vaultMountJoinKey: query.vaultMountJoinKey,
    pathId: query.pathId,
  });
  if (draft.key !== filterKey) {
    setDraft({
      key: filterKey,
      chainId: query.chainId,
      vaultMountJoinKey: query.vaultMountJoinKey,
      pathId: query.pathId,
    });
  }

  const limit = clampLimitNumber(query.limit);
  const pagerScopeKey = `${query.scopeId}|${query.state}|${limit}|${filterKey}|${reloadNonce}|${client ? "live" : "none"}`;
  const pager = useKeysetPager<string, SecretsIamSectionPage<SecretsIamSecretAccessPaths>>({
    enabled: client !== undefined && query.scopeId !== "",
    scopeKey: pagerScopeKey,
    load: (cursor, signal) =>
      loadSecretsIamSecretAccessPathsPage(
        client!,
        {
          afterPathId: cursor ?? undefined,
          chainId: query.chainId || undefined,
          limit,
          pathId: query.pathId || undefined,
          scopeId: query.scopeId,
          state: query.state || undefined,
          vaultMountJoinKey: query.vaultMountJoinKey || undefined,
        },
        { signal },
      ),
    nextCursor: (page) => page.data.nextCursor?.afterPathId ?? null,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load secret access paths",
    resetDataOnReload: true,
  });

  const selectionScope = `${pagerScopeKey}|${pager.pageNumber}`;
  const [selected, setSelected] = useState<{
    readonly id: string;
    readonly scope: string;
  } | null>(null);
  if (selected !== null && selected.scope !== selectionScope) setSelected(null);
  const activeId = selected !== null && selected.scope === selectionScope ? selected.id : null;

  const page = pager.page;
  const rows = page?.data.paths ?? [];
  const selectedRow: SecretsIamSecretAccessPath | null =
    activeId !== null ? (rows.find((row) => row.pathId === activeId) ?? null) : null;
  const showPager = page !== null || pager.error !== null || pager.pageNumber > 1;
  const hasFilters = Boolean(query.chainId || query.vaultMountJoinKey || query.pathId);

  function applyFilters(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    onPatchQuery({
      chain_id: draft.chainId || null,
      vault_mount_join_key: draft.vaultMountJoinKey || null,
      path_id: draft.pathId || null,
    });
  }

  return (
    <Panel
      sub="Vault policy-to-KV metadata fingerprints reachable from exact identity chains"
      title="Secret access paths"
    >
      <div className="secrets-iam-tab-body" data-testid="secrets-iam-paths-tab">
        {page ? <SecretsIamTruthBar truth={page.truth} /> : null}

        <form className="secrets-iam-subfilters" onSubmit={applyFilters}>
          <label>
            <span>Chain ID</span>
            <input
              aria-label="Path chain ID"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, chainId: e.target.value }))}
              placeholder="exact chain_id"
              value={draft.chainId}
            />
          </label>
          <label>
            <span>Vault mount</span>
            <input
              aria-label="Vault mount"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, vaultMountJoinKey: e.target.value }))}
              placeholder="vault_mount_join_key"
              value={draft.vaultMountJoinKey}
            />
          </label>
          <label>
            <span>Path ID</span>
            <input
              aria-label="Path ID"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, pathId: e.target.value }))}
              placeholder="exact path_id"
              value={draft.pathId}
            />
          </label>
          <div className="secrets-iam-subfilter-actions">
            <button className="btn-ghost active" type="submit">
              Filter
            </button>
            {hasFilters ? (
              <button
                className="btn-ghost"
                onClick={() =>
                  onPatchQuery({ chain_id: null, vault_mount_join_key: null, path_id: null })
                }
                type="button"
              >
                Clear
              </button>
            ) : null}
          </div>
        </form>

        {pager.error ? (
          <p className="src-err" role="alert">
            {pager.error}
          </p>
        ) : null}

        {pager.loading && page === null ? (
          <p className="empty">Loading secret access paths (page {pager.pageNumber})…</p>
        ) : rows.length === 0 && !pager.error ? (
          <p className="empty">No secret access paths match the active scope and filters.</p>
        ) : rows.length > 0 ? (
          <div className="secrets-iam-table-wrap">
            <table className="tbl secrets-iam-table">
              <thead>
                <tr>
                  <th>Path &amp; KV fingerprint</th>
                  <th>State</th>
                  <th>Capabilities</th>
                  <th>Chain / policy</th>
                  <th>Inspect</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => {
                  const isSelected = activeId === row.pathId;
                  return (
                    <tr
                      className={isSelected ? "secrets-iam-row selected" : "secrets-iam-row"}
                      key={row.pathId}
                    >
                      <td>
                        <div className="cell-stack">
                          <span className="t-name mono">{row.pathId}</span>
                          <small className="t-mut mono">
                            {shortSecretsValue(row.kvPathFingerprint || "—")}
                          </small>
                        </div>
                      </td>
                      <td>
                        <div className="cell-stack">
                          <Badge tone={stateBadgeTone(row.state)}>
                            {formatSecretsLabel(row.state || "unknown")}
                          </Badge>
                          {row.confidence ? (
                            <small className="t-mut">{formatSecretsLabel(row.confidence)}</small>
                          ) : null}
                        </div>
                      </td>
                      <td>
                        <SecretsIamTokenList values={row.capabilities} />
                      </td>
                      <td>
                        <div className="cell-stack">
                          <span className="mono">{row.chainId || "—"}</span>
                          <small className="t-mut mono">
                            {shortSecretsValue(row.vaultPolicyJoinKey || "—")}
                          </small>
                        </div>
                      </td>
                      <td>
                        <button
                          aria-pressed={isSelected}
                          className="btn-ghost secrets-iam-inspect-btn"
                          onClick={() =>
                            setSelected(
                              isSelected ? null : { id: row.pathId, scope: selectionScope },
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
        ) : null}

        {selectedRow ? (
          <SecretsIamInspectorShell
            actions={
              selectedRow.chainId ? (
                <button
                  className="btn-ghost"
                  onClick={() =>
                    onPivot("chains", {
                      chain_id: selectedRow.chainId,
                      workload_object_id: null,
                      service_account_join_key: null,
                      iam_role_fingerprint: null,
                      state: null,
                    })
                  }
                  type="button"
                >
                  View trust chain
                </button>
              ) : undefined
            }
            kicker="Secret access path detail"
            onClose={() => setSelected(null)}
            testId="secrets-iam-path-inspector"
            title={selectedRow.pathId}
          >
            <div>
              <dt>KV path fingerprint</dt>
              <dd className="mono">{selectedRow.kvPathFingerprint || "—"}</dd>
            </div>
            <div>
              <dt>Chain ID</dt>
              <dd className="mono">{selectedRow.chainId || "—"}</dd>
            </div>
            <div>
              <dt>Vault mount join key</dt>
              <dd className="mono">{selectedRow.vaultMountJoinKey || "—"}</dd>
            </div>
            <div>
              <dt>Vault policy join key</dt>
              <dd className="mono">{selectedRow.vaultPolicyJoinKey || "—"}</dd>
            </div>
            <div>
              <dt>Capabilities</dt>
              <dd>
                <SecretsIamTokenList values={selectedRow.capabilities} />
              </dd>
            </div>
            <div>
              <dt>Evidence fact IDs</dt>
              <dd className="mono">{selectedRow.evidenceFactIds.join(", ") || "—"}</dd>
            </div>
          </SecretsIamInspectorShell>
        ) : null}

        {showPager ? (
          <SecretsIamKeysetPager
            ariaLabel="Secret access paths pages"
            canNext={pager.canNext}
            canPrev={pager.canPrev}
            error={pager.error}
            loading={pager.loading}
            onNext={pager.next}
            onPrev={pager.prev}
            onRetry={pager.retry}
            pageNumber={pager.pageNumber}
            rowCount={page ? rows.length : null}
            truncated={page?.data.truncated === true}
          />
        ) : null}
      </div>
    </Panel>
  );
}
