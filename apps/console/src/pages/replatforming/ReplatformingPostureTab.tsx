// pages/replatforming/ReplatformingPostureTab.tsx
// Tab 1 (default): Rogue Cloud Resources & IaC Coverage posture across every
// observed cloud provider and account. Answers: "What rogue cloud resources do
// we have that aren't managed by Terraform, Terragrunt, Crossplane, or
// Kubernetes?" immediately on page open with zero empty-scope gate.

import { useMemo, useState } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  loadReplatformingPosture,
  loadRogueCloudResources,
  type TargetCloud,
} from "../../api/replatformingPosture";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { formatAccountDisplay, formatResourceIdentity } from "../../console/identityFormat";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { RouterSafeLink } from "../repositories/RouterSafeLink";

export interface ReplatformingPostureTabProps {
  readonly client?: EshuApiClient;
  readonly targetCloud: TargetCloud;
  readonly onOpenMigrationTab: () => void;
}

const ROGUE_PAGE_SIZE = 50;

export function ReplatformingPostureTab({
  client,
  targetCloud,
  onOpenMigrationTab,
}: ReplatformingPostureTabProps): React.JSX.Element {
  const [provider, setProvider] = useState("");
  const [accountId, setAccountId] = useState("");
  const [resourceType, setResourceType] = useState("");
  const [search, setSearch] = useState("");
  const [includeEphemeral, setIncludeEphemeral] = useState(false);
  const [offset, setOffset] = useState(0);
  const [retryNonce, setRetryNonce] = useState(0);

  const postureRes = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Connect an Eshu API to inspect IaC coverage."));
      return loadReplatformingPosture(
        client,
        {
          targetCloud,
          provider: provider || undefined,
          accountId: accountId || undefined,
          includeEphemeral,
        },
        { signal },
      );
    },
    [client, targetCloud, provider, accountId, includeEphemeral, retryNonce],
    {
      enabled: Boolean(client),
      fallbackError: "Failed to load replatforming IaC coverage posture.",
      initialLoading: Boolean(client),
      resetDataOnReload: true,
    },
  );

  const rogueRes = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Connect an Eshu API to list rogue resources."));
      return loadRogueCloudResources(
        client,
        {
          targetCloud,
          provider: provider || undefined,
          accountId: accountId || undefined,
          resourceType: resourceType || undefined,
          q: search.trim() || undefined,
          includeEphemeral,
          limit: ROGUE_PAGE_SIZE,
          offset,
        },
        { signal },
      );
    },
    [
      client,
      targetCloud,
      provider,
      accountId,
      resourceType,
      search,
      includeEphemeral,
      offset,
      retryNonce,
    ],
    {
      enabled: Boolean(client),
      fallbackError: "Failed to load rogue cloud resources.",
      initialLoading: Boolean(client),
      resetDataOnReload: true,
    },
  );

  const posture = postureRes.data;
  const roguePage = rogueRes.data;

  const providers = useMemo(() => {
    const seen = new Set<string>();
    for (const row of posture?.byAccount ?? []) seen.add(row.provider);
    return Array.from(seen).sort();
  }, [posture]);

  const accounts = useMemo(() => {
    const list = posture?.byAccount ?? [];
    return provider ? list.filter((row) => row.provider === provider) : list;
  }, [posture, provider]);

  const topRogueTypes = useMemo(() => {
    const rows = posture?.byResourceType ?? [];
    return rows
      .filter((row) => row.rogueCount > 0 && (includeEphemeral || !row.ephemeral))
      .slice(0, 12);
  }, [posture, includeEphemeral]);

  function resetFilters(): void {
    setProvider("");
    setAccountId("");
    setResourceType("");
    setSearch("");
    setOffset(0);
  }

  return (
    <div className="replatforming-section" data-testid="replatforming-posture-tab">
      {!client ? (
        <p className="empty">
          Connect a live Eshu API to inspect IaC coverage and rogue cloud resources.
        </p>
      ) : null}

      {postureRes.error ? (
        <div className="replatforming-wb-error" role="alert">
          <span>
            <strong>IaC posture unavailable:</strong> {postureRes.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      {posture ? (
        <>
          <div className="grid g-4">
            <StatTile
              color="var(--blue)"
              label="Cloud resources"
              sub={`${posture.byAccount.length} account scope${posture.byAccount.length === 1 ? "" : "s"}`}
              value={fmt(posture.summary.totalCloudResources)}
            />
            <StatTile
              color="var(--teal)"
              label="Managed by IaC"
              sub={`${posture.summary.iacCoveragePercent.toFixed(1)}% · TF ${fmt(posture.summary.managedByTerraform)} · K8s ${fmt(posture.summary.managedByKubernetes)} · XP ${fmt(posture.summary.managedByCrossplane)}`}
              value={fmt(posture.summary.managedByIac)}
            />
            <StatTile
              color="var(--crit)"
              label="Rogue / unmanaged infra"
              sub={`${fmt(posture.summary.rogueEphemeralCount)} ephemeral sub-resources separated`}
              value={fmt(posture.summary.rogueActionableCount)}
            />
            <StatTile
              color="var(--violet)"
              label="IaC footprint"
              sub={`TF mods ${fmt(posture.iacFootprint.terraformModules)} · TG ${fmt(posture.iacFootprint.terragruntConfigs)} · XP ${fmt(posture.iacFootprint.crossplaneXrds)} · K8s ${fmt(posture.iacFootprint.kubernetesResources)}`}
              value={fmt(
                posture.iacFootprint.terraformStateResources +
                  posture.iacFootprint.kubernetesResources +
                  posture.iacFootprint.crossplaneXrds,
              )}
            />
          </div>

          <div className="replatforming-filter-bar" aria-label="Posture scope filters">
            <div className="replatforming-pill-group" role="group" aria-label="Cloud provider">
              <button
                className={`replatforming-pill ${provider === "" ? "active" : ""}`}
                onClick={() => {
                  setProvider("");
                  setAccountId("");
                  setOffset(0);
                }}
                type="button"
              >
                All clouds
              </button>
              {providers.map((p) => (
                <button
                  key={p}
                  className={`replatforming-pill ${provider === p ? "active" : ""}`}
                  onClick={() => {
                    setProvider(p);
                    setAccountId("");
                    setOffset(0);
                  }}
                  type="button"
                >
                  {p.toUpperCase()}
                </button>
              ))}
            </div>

            <label className="replatforming-inline-field">
              <span>Account</span>
              <select
                aria-label="Filter by cloud account"
                className="popover-input mono"
                onChange={(event) => {
                  setAccountId(event.target.value);
                  setOffset(0);
                }}
                value={accountId}
              >
                <option value="">All accounts ({accounts.length})</option>
                {accounts.map((acct) => (
                  <option key={`${acct.provider}:${acct.accountId}`} value={acct.accountId}>
                    {formatAccountDisplay(acct.accountId, acct.accountName).combined} —{" "}
                    {fmt(acct.rogueActionable)} rogue
                  </option>
                ))}
              </select>
            </label>

            <label className="replatforming-toggle">
              <input
                checked={includeEphemeral}
                onChange={(event) => {
                  setIncludeEphemeral(event.target.checked);
                  setOffset(0);
                }}
                type="checkbox"
              />
              <span>Include ephemeral (ENIs, ECS tasks, SG rules)</span>
            </label>

            {provider || accountId || resourceType || search ? (
              <button className="btn ghost" onClick={resetFilters} type="button">
                Clear filters
              </button>
            ) : null}

            <button className="btn primary" onClick={onOpenMigrationTab} type="button">
              Estimate cloud move →
            </button>
          </div>

          <div className="replatforming-grid">
            <Panel
              title="IaC coverage by account"
              sub="Click any account row to filter its rogue unmanaged resources"
            >
              <div className="replatforming-table-wrap">
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>Account</th>
                      <th>Cloud</th>
                      <th>IaC</th>
                      <th>Rogue</th>
                      <th>Coverage</th>
                    </tr>
                  </thead>
                  <tbody>
                    {accounts.map((acct) => {
                      const acctDisp = formatAccountDisplay(acct.accountId, acct.accountName);
                      const isSelected = accountId === acct.accountId;
                      return (
                        <tr
                          className={isSelected ? "replatforming-row-selected" : undefined}
                          key={`${acct.provider}:${acct.accountId}`}
                          onClick={() => {
                            setAccountId(isSelected ? "" : acct.accountId);
                            setOffset(0);
                          }}
                          style={{ cursor: "pointer" }}
                        >
                          <td>
                            <div className="mono" style={{ fontWeight: 600 }}>
                              {acctDisp.primary}
                            </div>
                            {acctDisp.secondary ? (
                              <div className="mono t-mut" style={{ fontSize: "0.74rem" }}>
                                {acctDisp.secondary}
                              </div>
                            ) : null}
                          </td>
                          <td>
                            <Badge tone="neutral">{acct.provider}</Badge>
                          </td>
                          <td className="mono">{fmt(acct.managedByIac)}</td>
                          <td className="mono" style={{ color: "var(--crit)" }}>
                            {fmt(acct.rogueActionable)}
                          </td>
                          <td className="mono">{acct.iacCoveragePercent.toFixed(1)}%</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </Panel>

            <Panel
              title="Top unmanaged (rogue) resource types"
              sub="Click a resource type to isolate concrete unmanaged assets below"
            >
              <div className="replatforming-type-chips">
                {topRogueTypes.length === 0 ? (
                  <p className="empty">No rogue resource types in this scope.</p>
                ) : (
                  topRogueTypes.map((row) => (
                    <button
                      key={`${row.provider}:${row.resourceType}`}
                      className={`replatforming-type-card ${resourceType === row.resourceType ? "active" : ""}`}
                      onClick={() => {
                        setResourceType((cur) =>
                          cur === row.resourceType ? "" : row.resourceType,
                        );
                        setOffset(0);
                      }}
                      type="button"
                    >
                      <div className="replatforming-type-head">
                        <span className="mono">{row.resourceType}</span>
                        <Badge tone={row.migrationEffort === "high" ? "warn" : "teal"}>
                          {row.migrationEffort}
                        </Badge>
                      </div>
                      <div className="replatforming-type-counts">
                        <strong style={{ color: "var(--crit)" }}>
                          {fmt(row.rogueCount)} rogue
                        </strong>
                        <span className="t-mut">
                          {fmt(row.managedByIac)} in IaC · → {row.targetEquivalent}
                        </span>
                      </div>
                    </button>
                  ))
                )}
              </div>
            </Panel>
          </div>
        </>
      ) : postureRes.loading ? (
        <p className="empty" role="status">
          Analyzing cloud IaC coverage and rogue resources…
        </p>
      ) : null}

      <Panel
        title={`Rogue / unmanaged cloud resources${roguePage ? ` (${fmt(roguePage.totalCount)} total)` : ""}`}
        sub="Resources observed in cloud accounts with no Terraform, Terragrunt, Crossplane, or Kubernetes management edge"
        action={
          <input
            aria-label="Search rogue resources"
            className="popover-input"
            onChange={(event) => {
              setSearch(event.target.value);
              setOffset(0);
            }}
            placeholder="Filter by name, ID, type, ARN…"
            type="search"
            value={search}
          />
        }
      >
        {rogueRes.error ? (
          <div className="replatforming-wb-error" role="alert">
            <span>{rogueRes.error}</span>
            <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
              Retry
            </button>
          </div>
        ) : rogueRes.loading && !roguePage ? (
          <p className="empty" role="status">
            Loading concrete rogue resources…
          </p>
        ) : roguePage && roguePage.resources.length > 0 ? (
          <>
            <div className="replatforming-table-wrap">
              <table className="tbl replatforming-table">
                <thead>
                  <tr>
                    <th>Resource</th>
                    <th>Type</th>
                    <th>Account &amp; Region</th>
                    <th>Target ({targetCloud.toUpperCase()})</th>
                    <th>Effort</th>
                    <th>Inspect</th>
                  </tr>
                </thead>
                <tbody>
                  {roguePage.resources.map((res) => {
                    const idFmt = formatResourceIdentity({ id: res.resourceId, name: res.name });
                    const acctFmt = formatAccountDisplay(res.accountId, res.accountName);
                    return (
                      <tr key={res.uid || `${res.accountId}:${res.resourceId}`}>
                        <td>
                          <div style={{ fontWeight: 600 }}>{idFmt.primary}</div>
                          {idFmt.secondary ? (
                            <div className="mono t-mut" style={{ fontSize: "0.74rem" }}>
                              {idFmt.secondary}
                            </div>
                          ) : null}
                        </td>
                        <td className="mono">{res.resourceType}</td>
                        <td>
                          <div className="mono">{acctFmt.combined}</div>
                          {res.region ? (
                            <div className="t-mut" style={{ fontSize: "0.74rem" }}>
                              {res.provider} · {res.region}
                            </div>
                          ) : null}
                        </td>
                        <td>{res.targetEquivalent}</td>
                        <td>
                          <Badge
                            tone={
                              res.migrationEffort === "high"
                                ? "warn"
                                : res.migrationEffort === "low"
                                  ? "teal"
                                  : "violet"
                            }
                          >
                            {res.migrationEffort}
                          </Badge>
                        </td>
                        <td>
                          <div style={{ display: "flex", gap: 8 }}>
                            <RouterSafeLink
                              className="rel-edge-link"
                              to={`/cloud?q=${encodeURIComponent(res.resourceId || res.name)}`}
                            >
                              Cloud ↗
                            </RouterSafeLink>
                            <RouterSafeLink
                              className="rel-edge-link"
                              to={`/explorer?q=${encodeURIComponent(res.uid || res.resourceId)}`}
                            >
                              Graph ↗
                            </RouterSafeLink>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            <div className="replatforming-pagination">
              <span className="t-mut">
                Showing {offset + 1}–{offset + roguePage.resources.length} of{" "}
                {fmt(roguePage.totalCount)}
              </span>
              <button
                className="btn ghost"
                disabled={offset <= 0 || rogueRes.loading}
                onClick={() => setOffset((cur) => Math.max(0, cur - ROGUE_PAGE_SIZE))}
                type="button"
              >
                Previous
              </button>
              <button
                className="btn ghost"
                disabled={roguePage.nextOffset === null || rogueRes.loading}
                onClick={() => {
                  if (roguePage.nextOffset !== null) setOffset(roguePage.nextOffset);
                }}
                type="button"
              >
                Next
              </button>
            </div>
          </>
        ) : (
          <p className="empty">No rogue cloud resources match the current filters.</p>
        )}
      </Panel>
    </div>
  );
}
