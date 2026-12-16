// pages/exposure/ExposureSecurityGroupsTab.tsx
// Tab 3 (Security Groups): zero-useEffect workbench wired to
// GET /api/v0/security/network/security-groups (#12795).

import { useState, type FormEvent } from "react";

import { ExposureSecurityGroupsInspector } from "./ExposureSecurityGroupsInspector";
import {
  parseNonNegativeOffset,
  parsePositiveLimit,
  riskFlagTone,
  SECURITY_GROUP_RISK_OPTIONS,
} from "./exposureTabState";
import type { EshuApiClient } from "../../api/client";
import { loadSecurityGroupsPage } from "../../api/exposureWorkbench";
import { Badge, Panel, StatTile, TruthChip } from "../../components/atoms";
import { fmt, uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ExposureSecurityGroupsTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

interface SecurityGroupDraft {
  readonly accountId: string;
  readonly includeRules: boolean;
  readonly limit: number;
  readonly query: string;
  readonly region: string;
  readonly risk: string;
}

function draftFromParams(params: URLSearchParams): SecurityGroupDraft {
  return {
    accountId: params.get("account_id") ?? "",
    includeRules: (params.get("include_rules") ?? "").trim().toLowerCase() !== "false",
    limit: parsePositiveLimit(params.get("limit"), 25, 100),
    query: params.get("q") ?? "",
    region: params.get("region") ?? "",
    risk: params.get("risk") ?? "",
  };
}

export function ExposureSecurityGroupsTab({
  client,
  searchParams,
  setSearchParams,
}: ExposureSecurityGroupsTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const applied = draftFromParams(searchParams);
  const offset = parseNonNegativeOffset(searchParams.get("offset"));
  const filterSig = [
    applied.accountId,
    applied.region,
    applied.risk,
    applied.query,
    String(applied.includeRules),
    String(applied.limit),
  ].join("|");

  const [prevSig, setPrevSig] = useState(filterSig);
  const [draft, setDraft] = useState<SecurityGroupDraft>(() => applied);
  const [retryNonce, setRetryNonce] = useState(0);
  const [selectedUid, setSelectedUid] = useState<string | null>(null);

  if (prevSig !== filterSig) {
    setPrevSig(filterSig);
    setDraft(applied);
    setSelectedUid(null);
  }

  const res = useAsyncResource(
    (signal) =>
      loadSecurityGroupsPage(
        client!,
        {
          accountId: applied.accountId || undefined,
          includeRules: applied.includeRules,
          limit: applied.limit,
          offset,
          query: applied.query || undefined,
          region: applied.region || undefined,
          risk: applied.risk || undefined,
        },
        { signal },
      ),
    [client, filterSig, offset, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load AWS EC2 security groups.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  function commitParams(nextDraft: SecurityGroupDraft, nextOffset: number): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "security-groups");
    const setOrDel = (key: string, val: string): void => {
      const trimmed = val.trim();
      if (trimmed) next.set(key, trimmed);
      else next.delete(key);
    };
    setOrDel("account_id", nextDraft.accountId);
    setOrDel("region", nextDraft.region);
    setOrDel("risk", nextDraft.risk);
    setOrDel("q", nextDraft.query);
    if (!nextDraft.includeRules) next.set("include_rules", "false");
    else next.delete("include_rules");
    if (nextDraft.limit !== 25) next.set("limit", String(nextDraft.limit));
    else next.delete("limit");
    if (nextOffset > 0) next.set("offset", String(nextOffset));
    else next.delete("offset");
    setSearchParams(next, { replace: true });
  }

  function handleApply(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    commitParams(draft, 0);
  }

  function handleReset(): void {
    const cleared: SecurityGroupDraft = {
      accountId: "",
      includeRules: true,
      limit: 25,
      query: "",
      region: "",
      risk: "",
    };
    setDraft(cleared);
    commitParams(cleared, 0);
  }

  const data = res.data?.data ?? null;
  const groups = data?.securityGroups ?? [];
  const selected = groups.find((sg) => sg.uid === selectedUid) ?? null;
  const isLowerBound = data?.totalCountAccuracy === "lower_bound";
  const matchedLabel = data
    ? isLowerBound
      ? `${fmt(data.totalMatched)}+`
      : fmt(data.totalMatched)
    : "—";
  const riskyCount = groups.filter((sg) => sg.riskFlags.length > 0).length;
  const internetIngressGroups = groups.filter((sg) => sg.internetIngressCount > 0).length;
  const unusedGroups = groups.filter((sg) => sg.riskFlags.includes("unused")).length;
  const hasActiveFilters = Boolean(
    applied.accountId ||
    applied.region ||
    applied.risk ||
    applied.query ||
    !applied.includeRules ||
    applied.limit !== 25,
  );

  return (
    <div className="exposure-tab-body" data-testid="exposure-security-groups-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <div className="grid g-4">
        <StatTile
          color="var(--ember)"
          label="Matched groups"
          sub={
            isLowerBound
              ? `at least ${fmt(data?.totalMatched ?? 0)} (fetch cap reached)`
              : `showing ${groups.length} on page`
          }
          value={matchedLabel}
        />
        <StatTile
          color="var(--crit)"
          label="Flagged on page"
          sub="with active risk flags"
          value={data ? riskyCount : "—"}
        />
        <StatTile
          color="var(--med)"
          label="Internet ingress"
          sub="groups w/ 0.0.0.0/0 or ::/0"
          value={data ? internetIngressGroups : "—"}
        />
        <StatTile
          color="var(--teal)"
          label="Unused on page"
          sub="zero ENI attachments"
          value={data ? unusedGroups : "—"}
        />
      </div>

      <form className="exposure-filter-bar" onSubmit={handleApply}>
        <label className="exposure-filter-field">
          <span>Risk flag</span>
          <select
            aria-label="Security group risk filter"
            onChange={(e) => setDraft((prev) => ({ ...prev, risk: e.target.value }))}
            value={draft.risk}
          >
            <option value="">All risks</option>
            {SECURITY_GROUP_RISK_OPTIONS.map((opt) => (
              <option key={opt.id} value={opt.id}>
                {opt.label}
              </option>
            ))}
          </select>
        </label>

        <label className="exposure-filter-field">
          <span>Account ID</span>
          <input
            aria-label="Security group account ID"
            onChange={(e) => setDraft((prev) => ({ ...prev, accountId: e.target.value }))}
            placeholder="111122223333"
            type="text"
            value={draft.accountId}
          />
        </label>

        <label className="exposure-filter-field">
          <span>Region</span>
          <input
            aria-label="Security group region"
            onChange={(e) => setDraft((prev) => ({ ...prev, region: e.target.value }))}
            placeholder="us-east-1"
            type="text"
            value={draft.region}
          />
        </label>

        <label className="exposure-filter-field">
          <span>Search</span>
          <input
            aria-label="Security group search"
            onChange={(e) => setDraft((prev) => ({ ...prev, query: e.target.value }))}
            placeholder="Name, sg-…, or UID"
            type="text"
            value={draft.query}
          />
        </label>

        <label className="exposure-filter-field exposure-checkbox-field">
          <span>Include rules</span>
          <input
            aria-label="Include security group rules"
            checked={draft.includeRules}
            onChange={(e) => setDraft((prev) => ({ ...prev, includeRules: e.target.checked }))}
            type="checkbox"
          />
        </label>

        <label className="exposure-filter-field">
          <span>Page size</span>
          <select
            aria-label="Security groups page size"
            onChange={(e) => setDraft((prev) => ({ ...prev, limit: Number(e.target.value) }))}
            value={draft.limit}
          >
            <option value={10}>10</option>
            <option value={25}>25</option>
            <option value={50}>50</option>
            <option value={100}>100</option>
          </select>
        </label>

        <div className="exposure-filter-actions">
          <button className="btn-ghost active" type="submit">
            Apply filters
          </button>
          {hasActiveFilters ? (
            <button className="btn-ghost" onClick={handleReset} type="button">
              Reset
            </button>
          ) : null}
        </div>
      </form>

      <div className={selected ? "exposure-split" : undefined}>
        <div data-testid="exposure-sg-list-panel">
          <Panel
            action={
              res.data?.truth ? <TruthChip level={uiTruth(res.data.truth.level)} /> : undefined
            }
            className="flush"
            sub={
              data
                ? `GET /api/v0/security/network/security-groups · showing ${groups.length} of ${
                    isLowerBound ? `at least ${data.totalMatched}` : data.totalMatched
                  } matched${isLowerBound ? " (lower bound)" : ""}`
                : "GET /api/v0/security/network/security-groups"
            }
            title="AWS EC2 security groups"
          >
            {res.error !== null ? (
              <div className="exposure-error-pad">
                <div className="exposure-error-bar" role="alert">
                  <span>{res.error}</span>
                  <button
                    className="btn-ghost"
                    onClick={() => setRetryNonce((n) => n + 1)}
                    type="button"
                  >
                    Retry
                  </button>
                </div>
              </div>
            ) : null}

            {res.loading && groups.length === 0 && res.error === null ? (
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Loading security groups…</p>
              </div>
            ) : (
              <div className="table-scroll">
                <table className="tbl exposure-table">
                  <thead>
                    <tr>
                      <th>Security group</th>
                      <th>Risk flags</th>
                      <th>Ingress (net / total)</th>
                      <th>Egress (net / total)</th>
                      <th>ENIs</th>
                      <th>Account / Region</th>
                    </tr>
                  </thead>
                  <tbody>
                    {groups.map((sg) => {
                      const isSelected = sg.uid === selectedUid;
                      return (
                        <tr className={isSelected ? "selected" : undefined} key={sg.uid}>
                          <td className="t-name">
                            <button
                              aria-pressed={isSelected}
                              className="exposure-row-btn"
                              onClick={() => setSelectedUid(isSelected ? null : sg.uid)}
                              type="button"
                            >
                              <span className="mono">{sg.name || sg.resourceId}</span>
                              <span className="t-mut exposure-subcell">{sg.resourceId}</span>
                            </button>
                          </td>
                          <td>
                            <div className="row exposure-badge-row">
                              {sg.riskFlags.length > 0 ? (
                                sg.riskFlags.map((flag) => (
                                  <Badge key={flag} tone={riskFlagTone(flag)}>
                                    {flag}
                                  </Badge>
                                ))
                              ) : (
                                <Badge tone="teal">clean</Badge>
                              )}
                            </div>
                          </td>
                          <td className="mono">
                            {sg.internetIngressCount} / {sg.ingressRuleCount}
                          </td>
                          <td className="mono">
                            {sg.internetEgressCount} / {sg.egressRuleCount}
                          </td>
                          <td className="mono">{sg.attachedEniCount}</td>
                          <td>
                            <div className="cell-stack">
                              <span className="mono">{sg.accountName || sg.accountId || "—"}</span>
                              <span className="t-mut exposure-subcell">{sg.region || "—"}</span>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                    {groups.length === 0 && !res.loading ? (
                      <tr>
                        <td className="empty" colSpan={6}>
                          No AWS EC2 security groups matched the active filters.
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
            )}

            {data && (data.truncated || offset > 0) ? (
              <div className="pager-row">
                <span className="t-mut exposure-subcell">
                  Offset {offset} of{" "}
                  {isLowerBound ? `at least ${data.totalMatched}` : data.totalMatched}
                </span>
                <button
                  className="btn-ghost"
                  disabled={offset <= 0 || res.loading}
                  onClick={() => commitParams(applied, Math.max(0, offset - applied.limit))}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn-ghost"
                  disabled={!data.truncated || data.nextOffset === null || res.loading}
                  onClick={() => {
                    if (data.nextOffset !== null) commitParams(applied, data.nextOffset);
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            ) : null}
          </Panel>
        </div>

        {selected ? (
          <ExposureSecurityGroupsInspector
            group={selected}
            includeRules={applied.includeRules}
            onClose={() => setSelectedUid(null)}
          />
        ) : null}
      </div>
    </div>
  );
}
