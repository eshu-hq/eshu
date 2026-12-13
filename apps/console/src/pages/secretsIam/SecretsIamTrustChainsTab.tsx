// pages/secretsIam/SecretsIamTrustChainsTab.tsx
// Tab 2 (Identity trust chains) — lazy-loaded keyset-paged table with Go
// server-side filters (chain_id, workload_object_id, service_account_join_key,
// iam_role_fingerprint), row inspector, and cross-tab pivots to Access paths
// and Posture gaps.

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
  loadSecretsIamTrustChainsPage,
  type SecretsIamSectionPage,
  type SecretsIamTrustChain,
  type SecretsIamTrustChains,
} from "../../api/secretsIam";
import { Badge, Panel } from "../../components/atoms";
import { useKeysetPager } from "../cloud/useKeysetPager";

export default function SecretsIamTrustChainsTab({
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
  const filterKey = `${query.chainId}|${query.workloadObjectId}|${query.serviceAccountJoinKey}|${query.iamRoleFingerprint}`;
  const [draft, setDraft] = useState({
    key: filterKey,
    chainId: query.chainId,
    workloadObjectId: query.workloadObjectId,
    serviceAccountJoinKey: query.serviceAccountJoinKey,
    iamRoleFingerprint: query.iamRoleFingerprint,
  });
  if (draft.key !== filterKey) {
    setDraft({
      key: filterKey,
      chainId: query.chainId,
      workloadObjectId: query.workloadObjectId,
      serviceAccountJoinKey: query.serviceAccountJoinKey,
      iamRoleFingerprint: query.iamRoleFingerprint,
    });
  }

  const limit = clampLimitNumber(query.limit);
  const pagerScopeKey = `${query.scopeId}|${query.state}|${limit}|${filterKey}|${reloadNonce}|${client ? "live" : "none"}`;
  const pager = useKeysetPager<string, SecretsIamSectionPage<SecretsIamTrustChains>>({
    enabled: client !== undefined && query.scopeId !== "",
    scopeKey: pagerScopeKey,
    load: (cursor, signal) =>
      loadSecretsIamTrustChainsPage(
        client!,
        {
          afterChainId: cursor ?? undefined,
          chainId: query.chainId || undefined,
          iamRoleFingerprint: query.iamRoleFingerprint || undefined,
          limit,
          scopeId: query.scopeId,
          serviceAccountJoinKey: query.serviceAccountJoinKey || undefined,
          state: query.state || undefined,
          workloadObjectId: query.workloadObjectId || undefined,
        },
        { signal },
      ),
    nextCursor: (page) => page.data.nextCursor?.afterChainId ?? null,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load identity trust chains",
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
  const rows = page?.data.chains ?? [];
  const selectedRow: SecretsIamTrustChain | null =
    activeId !== null ? (rows.find((row) => row.chainId === activeId) ?? null) : null;
  const showPager = page !== null || pager.error !== null || pager.pageNumber > 1;
  const hasFilters = Boolean(
    query.chainId ||
    query.workloadObjectId ||
    query.serviceAccountJoinKey ||
    query.iamRoleFingerprint,
  );

  function applyFilters(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    onPatchQuery({
      chain_id: draft.chainId || null,
      workload_object_id: draft.workloadObjectId || null,
      service_account_join_key: draft.serviceAccountJoinKey || null,
      iam_role_fingerprint: draft.iamRoleFingerprint || null,
    });
  }

  return (
    <Panel
      sub="Workload → service account → IAM / Vault role trust chains with keyset pagination"
      title="Identity trust chains"
    >
      <div className="secrets-iam-tab-body" data-testid="secrets-iam-chains-tab">
        {page ? <SecretsIamTruthBar truth={page.truth} /> : null}

        <form className="secrets-iam-subfilters" onSubmit={applyFilters}>
          <label>
            <span>Chain ID</span>
            <input
              aria-label="Chain ID"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, chainId: e.target.value }))}
              placeholder="exact chain_id"
              value={draft.chainId}
            />
          </label>
          <label>
            <span>Workload ID</span>
            <input
              aria-label="Workload ID"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, workloadObjectId: e.target.value }))}
              placeholder="workload_object_id"
              value={draft.workloadObjectId}
            />
          </label>
          <label>
            <span>Service account</span>
            <input
              aria-label="Service account"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, serviceAccountJoinKey: e.target.value }))}
              placeholder="service_account_join_key"
              value={draft.serviceAccountJoinKey}
            />
          </label>
          <label>
            <span>IAM role fingerprint</span>
            <input
              aria-label="IAM role fingerprint"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, iamRoleFingerprint: e.target.value }))}
              placeholder="iam_role_fingerprint"
              value={draft.iamRoleFingerprint}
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
                  onPatchQuery({
                    chain_id: null,
                    workload_object_id: null,
                    service_account_join_key: null,
                    iam_role_fingerprint: null,
                  })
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
          <p className="empty">Loading identity trust chains (page {pager.pageNumber})…</p>
        ) : rows.length === 0 && !pager.error ? (
          <p className="empty">No identity trust chains match the active scope and filters.</p>
        ) : rows.length > 0 ? (
          <div className="secrets-iam-table-wrap">
            <table className="tbl secrets-iam-table">
              <thead>
                <tr>
                  <th>Chain &amp; workload</th>
                  <th>State</th>
                  <th>Service account / IAM role</th>
                  <th>Vault role / policies</th>
                  <th>Inspect</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((chain) => {
                  const isSelected = activeId === chain.chainId;
                  return (
                    <tr
                      className={isSelected ? "secrets-iam-row selected" : "secrets-iam-row"}
                      key={chain.chainId}
                    >
                      <td>
                        <div className="cell-stack">
                          <span className="t-name mono">{chain.chainId}</span>
                          <small className="t-mut mono">
                            {[chain.workloadKind, chain.workloadObjectId]
                              .filter(Boolean)
                              .join(" · ") || "—"}
                          </small>
                        </div>
                      </td>
                      <td>
                        <div className="cell-stack">
                          <Badge tone={stateBadgeTone(chain.state)}>
                            {formatSecretsLabel(chain.state || "unknown")}
                          </Badge>
                          {chain.confidence ? (
                            <small className="t-mut">{formatSecretsLabel(chain.confidence)}</small>
                          ) : null}
                        </div>
                      </td>
                      <td>
                        <div className="cell-stack">
                          <span className="mono">
                            {shortSecretsValue(chain.serviceAccountJoinKey || "—")}
                          </span>
                          <small className="t-mut mono">
                            {shortSecretsValue(chain.iamRoleFingerprint || "—")}
                          </small>
                        </div>
                      </td>
                      <td>
                        <div className="cell-stack">
                          {chain.vaultRoleJoinKey ? (
                            <span className="mono">
                              {shortSecretsValue(chain.vaultRoleJoinKey)}
                            </span>
                          ) : null}
                          <SecretsIamTokenList
                            raw={chain.missingEvidence.length === 0}
                            values={
                              chain.missingEvidence.length > 0
                                ? chain.missingEvidence
                                : chain.vaultPolicyJoinKeys
                            }
                          />
                        </div>
                      </td>
                      <td>
                        <button
                          aria-pressed={isSelected}
                          className="btn-ghost secrets-iam-inspect-btn"
                          onClick={() =>
                            setSelected(
                              isSelected ? null : { id: chain.chainId, scope: selectionScope },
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
              <>
                <button
                  className="btn-ghost"
                  onClick={() =>
                    onPivot("paths", {
                      chain_id: selectedRow.chainId,
                      path_id: null,
                      vault_mount_join_key: null,
                      state: null,
                    })
                  }
                  type="button"
                >
                  View access paths
                </button>
                {selectedRow.serviceAccountJoinKey ? (
                  <button
                    className="btn-ghost"
                    onClick={() =>
                      onPivot("gaps", {
                        service_account_join_key: selectedRow.serviceAccountJoinKey,
                        gap_id: null,
                        gap_type: null,
                        state: null,
                      })
                    }
                    type="button"
                  >
                    View posture gaps
                  </button>
                ) : null}
              </>
            }
            kicker="Identity trust chain detail"
            onClose={() => setSelected(null)}
            testId="secrets-iam-chain-inspector"
            title={selectedRow.chainId}
          >
            <div>
              <dt>Workload</dt>
              <dd className="mono">
                {[selectedRow.workloadKind, selectedRow.workloadObjectId]
                  .filter(Boolean)
                  .join(" · ") || "—"}
              </dd>
            </div>
            <div>
              <dt>Service account join key</dt>
              <dd className="mono">{selectedRow.serviceAccountJoinKey || "—"}</dd>
            </div>
            <div>
              <dt>IAM role fingerprint</dt>
              <dd className="mono">{selectedRow.iamRoleFingerprint || "—"}</dd>
            </div>
            <div>
              <dt>Vault role / mount</dt>
              <dd className="mono">
                {[selectedRow.vaultRoleJoinKey, selectedRow.vaultMountJoinKey]
                  .filter(Boolean)
                  .join(" · ") || "—"}
              </dd>
            </div>
            <div>
              <dt>Vault policies</dt>
              <dd>
                <SecretsIamTokenList raw values={selectedRow.vaultPolicyJoinKeys} />
              </dd>
            </div>
            <div>
              <dt>Missing evidence</dt>
              <dd>
                <SecretsIamTokenList values={selectedRow.missingEvidence} />
              </dd>
            </div>
            <div>
              <dt>Source scopes &amp; generations</dt>
              <dd className="mono">
                {[...selectedRow.sourceScopes, ...selectedRow.sourceGenerations].join(", ") || "—"}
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
            ariaLabel="Identity trust chains pages"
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
