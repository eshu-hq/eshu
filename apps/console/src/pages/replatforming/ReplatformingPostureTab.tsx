// pages/replatforming/ReplatformingPostureTab.tsx
// Tab 1 (default): Rogue Cloud Resources & IaC Coverage posture across every
// observed cloud provider and account. Answers: "What rogue cloud resources do
// we have that aren't managed by Terraform, Terragrunt, Crossplane, or
// Kubernetes?" immediately on page open with zero empty-scope gate.

import { useMemo, useState } from "react";

import { ReplatformingRogueTable } from "./ReplatformingRogueTable";
import type { EshuApiClient } from "../../api/client";
import {
  loadReplatformingPosture,
  loadRogueCloudResources,
  type TargetCloud,
} from "../../api/replatformingPosture";
import { Badge, Panel } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import { formatAccountDisplay } from "../../console/identityFormat";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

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
  const [draftSearch, setDraftSearch] = useState("");
  const [appliedSearch, setAppliedSearch] = useState("");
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
          q: appliedSearch.trim() || undefined,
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
      appliedSearch,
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
    setDraftSearch("");
    setAppliedSearch("");
    setIncludeEphemeral(false);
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
          <StudioBentoStrip
            ariaLabel="IaC coverage and rogue posture"
            tiles={[
              {
                id: "cloud-resources",
                kicker: "Cloud resources",
                sub: `${posture.byAccount.length} account scope${posture.byAccount.length === 1 ? "" : "s"}`,
                tone: "teal",
                value: fmt(posture.summary.totalCloudResources),
              },
              {
                id: "managed-by-iac",
                kicker: "Managed by IaC",
                sub: `${posture.summary.iacCoveragePercent.toFixed(1)}% · TF ${fmt(posture.summary.managedByTerraform)} · K8s ${fmt(posture.summary.managedByKubernetes)} · XP ${fmt(posture.summary.managedByCrossplane)}`,
                tone: "teal",
                value: fmt(posture.summary.managedByIac),
              },
              {
                id: "rogue-unmanaged-infra",
                kicker: "Rogue / unmanaged infra",
                sub: `${fmt(posture.summary.rogueEphemeralCount)} ephemeral sub-resources separated`,
                tone: "crit",
                value: fmt(posture.summary.rogueActionableCount),
              },
              {
                id: "iac-footprint",
                kicker: "IaC footprint",
                sub: `TF mods ${fmt(posture.iacFootprint.terraformModules)} · TG ${fmt(posture.iacFootprint.terragruntConfigs)} · XP ${fmt(posture.iacFootprint.crossplaneXrds)} · K8s ${fmt(posture.iacFootprint.kubernetesResources)}`,
                tone: "violet",
                value: fmt(
                  posture.iacFootprint.terraformStateResources +
                    posture.iacFootprint.kubernetesResources +
                    posture.iacFootprint.crossplaneXrds,
                ),
              },
            ]}
          />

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

            {provider ||
            accountId ||
            resourceType ||
            draftSearch ||
            appliedSearch ||
            includeEphemeral ? (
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
              <div className="replatforming-account-wrap">
                <table className="tbl replatforming-account-table">
                  <thead>
                    <tr>
                      <th>Account</th>
                      <th>Cloud</th>
                      <th className="num">IaC</th>
                      <th className="num">Rogue</th>
                      <th aria-label="Coverage" className="num">
                        <abbr title="Coverage">Cov</abbr>
                      </th>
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
                          <td className="replatforming-account-cell">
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
                          <td className="mono num">{fmt(acct.managedByIac)}</td>
                          <td className="mono num" style={{ color: "var(--crit)" }}>
                            {fmt(acct.rogueActionable)}
                          </td>
                          <td className="mono num">{acct.iacCoveragePercent.toFixed(1)}%</td>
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

      <ReplatformingRogueTable
        draftSearch={draftSearch}
        error={rogueRes.error}
        loading={rogueRes.loading}
        offset={offset}
        onDraftSearchChange={(next) => {
          setDraftSearch(next);
          if (next === "" && appliedSearch !== "") {
            setAppliedSearch("");
            setOffset(0);
          }
        }}
        onOffsetChange={setOffset}
        onRetry={() => setRetryNonce((n) => n + 1)}
        onSubmitSearch={() => {
          setAppliedSearch(draftSearch.trim());
          setOffset(0);
        }}
        pageSize={ROGUE_PAGE_SIZE}
        roguePage={roguePage}
        targetCloud={targetCloud}
      />
    </div>
  );
}
