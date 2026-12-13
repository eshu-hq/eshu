// pages/secretsIam/SecretsIamPrivilegeTab.tsx
// Tab 4 (Privilege posture) — lazy-loaded keyset-paged table with Go
// server-side filters (risk_type, severity, observation_id) and row inspector.

import { useState, type FormEvent } from "react";

import {
  SecretsIamInspectorShell,
  SecretsIamKeysetPager,
  SecretsIamTruthBar,
} from "./SecretsIamShared";
import {
  clampLimitNumber,
  formatSecretsLabel,
  shortSecretsValue,
  stateBadgeTone,
  type SecretsIamQueryState,
} from "./secretsIamTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadSecretsIamPrivilegeObservationsPage,
  type SecretsIamPrivilegeObservation,
  type SecretsIamPrivilegeObservations,
  type SecretsIamSectionPage,
} from "../../api/secretsIam";
import { Badge, Panel } from "../../components/atoms";
import { useKeysetPager } from "../cloud/useKeysetPager";

export default function SecretsIamPrivilegeTab({
  client,
  onPatchQuery,
  query,
  reloadNonce,
}: {
  readonly client?: EshuApiClient;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly query: SecretsIamQueryState;
  readonly reloadNonce: number;
}): React.JSX.Element {
  const filterKey = `${query.riskType}|${query.severity}|${query.observationId}`;
  const [draft, setDraft] = useState({
    key: filterKey,
    riskType: query.riskType,
    severity: query.severity,
    observationId: query.observationId,
  });
  if (draft.key !== filterKey) {
    setDraft({
      key: filterKey,
      riskType: query.riskType,
      severity: query.severity,
      observationId: query.observationId,
    });
  }

  const limit = clampLimitNumber(query.limit);
  const pagerScopeKey = `${query.scopeId}|${query.state}|${limit}|${filterKey}|${reloadNonce}|${client ? "live" : "none"}`;
  const pager = useKeysetPager<string, SecretsIamSectionPage<SecretsIamPrivilegeObservations>>({
    enabled: client !== undefined && query.scopeId !== "",
    scopeKey: pagerScopeKey,
    load: (cursor, signal) =>
      loadSecretsIamPrivilegeObservationsPage(
        client!,
        {
          afterObservationId: cursor ?? undefined,
          limit,
          observationId: query.observationId || undefined,
          riskType: query.riskType || undefined,
          scopeId: query.scopeId,
          severity: query.severity || undefined,
          state: query.state || undefined,
        },
        { signal },
      ),
    nextCursor: (page) => page.data.nextCursor?.afterObservationId ?? null,
    cursorKey: (cursor) => cursor ?? "",
    fallbackError: "failed to load privilege posture observations",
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
  const rows = page?.data.observations ?? [];
  const selectedRow: SecretsIamPrivilegeObservation | null =
    activeId !== null ? (rows.find((row) => row.observationId === activeId) ?? null) : null;
  const showPager = page !== null || pager.error !== null || pager.pageNumber > 1;
  const hasFilters = Boolean(query.riskType || query.severity || query.observationId);

  function applyFilters(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    onPatchQuery({
      risk_type: draft.riskType || null,
      severity: draft.severity || null,
      observation_id: draft.observationId || null,
    });
  }

  return (
    <Panel
      sub="Provenance-only broad or partial privilege observations kept separate from exact paths"
      title="Privilege posture"
    >
      <div className="secrets-iam-tab-body" data-testid="secrets-iam-privileges-tab">
        {page ? <SecretsIamTruthBar truth={page.truth} /> : null}

        <form className="secrets-iam-subfilters" onSubmit={applyFilters}>
          <label>
            <span>Risk type</span>
            <input
              aria-label="Risk type"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, riskType: e.target.value }))}
              placeholder="e.g. wildcard_action"
              value={draft.riskType}
            />
          </label>
          <label>
            <span>Severity</span>
            <input
              aria-label="Severity"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, severity: e.target.value }))}
              placeholder="e.g. high, medium"
              value={draft.severity}
            />
          </label>
          <label>
            <span>Observation ID</span>
            <input
              aria-label="Observation ID"
              className="popover-input mono"
              onChange={(e) => setDraft((d) => ({ ...d, observationId: e.target.value }))}
              placeholder="exact observation_id"
              value={draft.observationId}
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
                  onPatchQuery({ risk_type: null, severity: null, observation_id: null })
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
          <p className="empty">Loading privilege observations (page {pager.pageNumber})…</p>
        ) : rows.length === 0 && !pager.error ? (
          <p className="empty">No privilege posture observations match the active filters.</p>
        ) : rows.length > 0 ? (
          <div className="secrets-iam-table-wrap">
            <table className="tbl secrets-iam-table">
              <thead>
                <tr>
                  <th>Risk &amp; subject</th>
                  <th>Severity / state</th>
                  <th>Reason</th>
                  <th>Inspect</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => {
                  const isSelected = activeId === row.observationId;
                  return (
                    <tr
                      className={isSelected ? "secrets-iam-row selected" : "secrets-iam-row"}
                      key={row.observationId}
                    >
                      <td>
                        <div className="cell-stack">
                          <span className="t-name">
                            {formatSecretsLabel(row.riskType || row.observationId)}
                          </span>
                          <small className="t-mut mono">
                            {shortSecretsValue(row.subjectFingerprint || row.observationId)}
                          </small>
                        </div>
                      </td>
                      <td>
                        <div className="cell-stack">
                          <Badge tone={stateBadgeTone(row.severity || row.state)}>
                            {formatSecretsLabel(row.severity || row.state || "unknown")}
                          </Badge>
                          <small className="t-mut">{formatSecretsLabel(row.state)}</small>
                        </div>
                      </td>
                      <td>{row.reason || "No reason returned."}</td>
                      <td>
                        <button
                          aria-pressed={isSelected}
                          className="btn-ghost secrets-iam-inspect-btn"
                          onClick={() =>
                            setSelected(
                              isSelected ? null : { id: row.observationId, scope: selectionScope },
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
            kicker="Privilege observation detail"
            onClose={() => setSelected(null)}
            testId="secrets-iam-privilege-inspector"
            title={selectedRow.observationId}
          >
            <div>
              <dt>Risk type</dt>
              <dd className="mono">{selectedRow.riskType || "—"}</dd>
            </div>
            <div>
              <dt>Severity / state</dt>
              <dd>
                {formatSecretsLabel(selectedRow.severity || "—")} ·{" "}
                {formatSecretsLabel(selectedRow.state || "—")}
              </dd>
            </div>
            <div>
              <dt>Confidence</dt>
              <dd>{formatSecretsLabel(selectedRow.confidence || "—")}</dd>
            </div>
            <div>
              <dt>Subject fingerprint</dt>
              <dd className="mono">{selectedRow.subjectFingerprint || "—"}</dd>
            </div>
            <div>
              <dt>Reason</dt>
              <dd>{selectedRow.reason || "No reason returned."}</dd>
            </div>
            <div>
              <dt>Evidence fact IDs</dt>
              <dd className="mono">{selectedRow.evidenceFactIds.join(", ") || "—"}</dd>
            </div>
          </SecretsIamInspectorShell>
        ) : null}

        {showPager ? (
          <SecretsIamKeysetPager
            ariaLabel="Privilege observations pages"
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
