// pages/secretsIam/SecretsIamGapsTab.tsx
// Tab 5 (Posture gaps) — lazy-loaded keyset-paged table with Go server-side
// filters (gap_type, service_account_join_key, gap_id), row inspector, and
// 1-click pivot back to Trust chains by service_account_join_key.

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
  loadSecretsIamPostureGapsPage,
  type SecretsIamPostureGap,
  type SecretsIamPostureGaps,
  type SecretsIamSectionPage,
} from "../../api/secretsIam";
import { Badge, Panel } from "../../components/atoms";
import { useKeysetPager } from "../cloud/useKeysetPager";

export default function SecretsIamGapsTab({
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
  const filterKey = `${query.gapType}|${query.serviceAccountJoinKey}|${query.gapId}`;
  const [draft, setDraft] = useState({
    key: filterKey,
    gapType: query.gapType,
    serviceAccountJoinKey: query.serviceAccountJoinKey,
    gapId: query.gapId,
  });
  if (draft.key !== filterKey) {
    setDraft({
      key: filterKey,
      gapType: query.gapType,
      serviceAccountJoinKey: query.serviceAccountJoinKey,
      gapId: query.gapId,
    });
  }

  const limit = clampLimitNumber(query.limit);
  const pagerScopeKey = `${query.scopeId}|${query.state}|${limit}|${filterKey}|${reloadNonce}|${client ? "live" : "none"}`;
  const pager = useKeysetPager<string, SecretsIamSectionPage<SecretsIamPostureGaps>>({
    enabled: client !== undefined && query.scopeId !== "",
    scopeKey: pagerScopeKey,
    load: (cursor, signal) =>
      loadSecretsIamPostureGapsPage(
        client!,
        {
          afterGapId: cursor ?? undefined,
          gapId: query.gapId || undefined,
          gapType: query.gapType || undefined,
          limit,
          scopeId: query.scopeId,
          serviceAccountJoinKey: query.serviceAccountJoinKey || undefined,
          state: query.state || undefined,
        },
        { signal },
      ),
    nextCursor: (page) => page.data.nextCursor?.afterGapId ?? null,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load posture gaps",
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
  const rows = page?.data.gaps ?? [];
  const selectedRow: SecretsIamPostureGap | null =
    activeId !== null ? (rows.find((row) => row.gapId === activeId) ?? null) : null;
  const showPager = page !== null || pager.error !== null || pager.pageNumber > 1;
  const hasFilters = Boolean(query.gapType || query.serviceAccountJoinKey || query.gapId);

  function applyFilters(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    onPatchQuery({
      gap_type: draft.gapType || null,
      service_account_join_key: draft.serviceAccountJoinKey || null,
      gap_id: draft.gapId || null,
    });
  }

  return (
    <Panel
      sub="Missing, stale, permission-hidden, and unsupported evidence blocking exact truth"
      title="Posture gaps"
    >
      <div className="secrets-iam-tab-body" data-testid="secrets-iam-gaps-tab">
        {page ? <SecretsIamTruthBar truth={page.truth} /> : null}

        <form className="secrets-iam-subfilters" onSubmit={applyFilters}>
          <label>
            <span>Gap type</span>
            <input
              aria-label="Gap type"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, gapType: e.target.value }))}
              placeholder="e.g. missing_evidence"
              value={draft.gapType}
            />
          </label>
          <label>
            <span>Service account</span>
            <input
              aria-label="Gap service account"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, serviceAccountJoinKey: e.target.value }))}
              placeholder="service_account_join_key"
              value={draft.serviceAccountJoinKey}
            />
          </label>
          <label>
            <span>Gap ID</span>
            <input
              aria-label="Gap ID"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, gapId: e.target.value }))}
              placeholder="exact gap_id"
              value={draft.gapId}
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
                  onPatchQuery({ gap_type: null, service_account_join_key: null, gap_id: null })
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
          <p className="empty">Loading posture gaps (page {pager.pageNumber})…</p>
        ) : rows.length === 0 && !pager.error ? (
          <p className="empty">No posture gaps match the active scope and filters.</p>
        ) : rows.length > 0 ? (
          <div className="secrets-iam-table-wrap">
            <table className="tbl secrets-iam-table">
              <thead>
                <tr>
                  <th>Gap &amp; service account</th>
                  <th>State</th>
                  <th>Missing / unsupported</th>
                  <th>Reason</th>
                  <th>Inspect</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((gap) => {
                  const isSelected = activeId === gap.gapId;
                  return (
                    <tr
                      className={isSelected ? "secrets-iam-row selected" : "secrets-iam-row"}
                      key={gap.gapId}
                    >
                      <td>
                        <div className="cell-stack">
                          <span className="t-name">
                            {formatSecretsLabel(gap.gapType || gap.gapId)}
                          </span>
                          <small className="t-mut mono">
                            {shortSecretsValue(gap.serviceAccountJoinKey || gap.gapId)}
                          </small>
                        </div>
                      </td>
                      <td>
                        <Badge tone={stateBadgeTone(gap.state)}>
                          {formatSecretsLabel(gap.state || "unknown")}
                        </Badge>
                      </td>
                      <td>
                        <SecretsIamTokenList
                          values={
                            gap.missingEvidence.length > 0
                              ? gap.missingEvidence
                              : gap.unsupportedLayers
                          }
                        />
                      </td>
                      <td>{gap.reason || "No reason returned."}</td>
                      <td>
                        <button
                          aria-pressed={isSelected}
                          className="btn-ghost secrets-iam-inspect-btn"
                          onClick={() =>
                            setSelected(
                              isSelected ? null : { id: gap.gapId, scope: selectionScope },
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
              selectedRow.serviceAccountJoinKey ? (
                <button
                  className="btn-ghost"
                  onClick={() =>
                    onPivot("chains", {
                      service_account_join_key: selectedRow.serviceAccountJoinKey,
                      chain_id: null,
                      workload_object_id: null,
                      iam_role_fingerprint: null,
                      state: null,
                    })
                  }
                  type="button"
                >
                  View trust chains
                </button>
              ) : undefined
            }
            kicker="Posture gap detail"
            onClose={() => setSelected(null)}
            testId="secrets-iam-gap-inspector"
            title={selectedRow.gapId}
          >
            <div>
              <dt>Gap type</dt>
              <dd className="mono">{selectedRow.gapType || "—"}</dd>
            </div>
            <div>
              <dt>State</dt>
              <dd>{formatSecretsLabel(selectedRow.state || "—")}</dd>
            </div>
            <div>
              <dt>Service account join key</dt>
              <dd className="mono">{selectedRow.serviceAccountJoinKey || "—"}</dd>
            </div>
            <div>
              <dt>Reason</dt>
              <dd>{selectedRow.reason || "No reason returned."}</dd>
            </div>
            <div>
              <dt>Missing evidence</dt>
              <dd>
                <SecretsIamTokenList values={selectedRow.missingEvidence} />
              </dd>
            </div>
            <div>
              <dt>Unsupported layers</dt>
              <dd>
                <SecretsIamTokenList values={selectedRow.unsupportedLayers} />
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
            ariaLabel="Posture gaps pages"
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
