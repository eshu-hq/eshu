// pages/replatforming/ReplatformingMigrationTab.tsx
// Tab 2 (lazy): Cloud Provider Migration Estimator.
// Answers: "What would it take to move our current IaC and non-IaC resources
// to another cloud provider?" with a Target Cloud selector (GCP, Azure,
// Kubernetes/Cloud-Agnostic), 2-phase effort roadmap, portability tier
// breakdown, and per-resource-type substitution & effort matrix.

import { useMemo, useState } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  loadReplatformingPosture,
  TARGET_CLOUDS,
  type PortabilityTier,
  type TargetCloud,
} from "../../api/replatformingPosture";
import { Badge, Panel } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import { formatAccountDisplay } from "../../console/identityFormat";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ReplatformingMigrationTabProps {
  readonly client?: EshuApiClient;
  readonly targetCloud: TargetCloud;
  readonly onTargetCloudChange: (next: TargetCloud) => void;
}

export function ReplatformingMigrationTab({
  client,
  targetCloud,
  onTargetCloudChange,
}: ReplatformingMigrationTabProps): React.JSX.Element {
  const [accountId, setAccountId] = useState("");
  const [tierFilter, setTierFilter] = useState<PortabilityTier | "all">("all");
  const [includeEphemeral, setIncludeEphemeral] = useState(false);
  const [retryNonce, setRetryNonce] = useState(0);

  const postureRes = useAsyncResource(
    (signal) => {
      if (!client)
        return Promise.reject(new Error("Connect an Eshu API to estimate cloud migration."));
      return loadReplatformingPosture(
        client,
        {
          targetCloud,
          accountId: accountId || undefined,
          includeEphemeral,
        },
        { signal },
      );
    },
    [client, targetCloud, accountId, includeEphemeral, retryNonce],
    {
      enabled: Boolean(client),
      fallbackError: "Failed to load cloud migration estimate.",
      initialLoading: Boolean(client),
      resetDataOnReload: true,
    },
  );

  const posture = postureRes.data;
  const rows = useMemo(() => {
    const all = posture?.byResourceType ?? [];
    return all.filter((row) => {
      if (!includeEphemeral && row.ephemeral) return false;
      if (tierFilter !== "all" && row.portabilityTier !== tierFilter) return false;
      return true;
    });
  }, [posture, includeEphemeral, tierFilter]);

  const targetMeta = TARGET_CLOUDS.find((t) => t.id === targetCloud) ?? TARGET_CLOUDS[0];

  return (
    <div className="replatforming-section" data-testid="replatforming-migration-tab">
      <div className="replatforming-filter-bar" aria-label="Target cloud migration controls">
        <div className="replatforming-pill-group" role="group" aria-label="Target cloud provider">
          {TARGET_CLOUDS.map((target) => (
            <button
              key={target.id}
              className={`replatforming-pill ${targetCloud === target.id ? "active" : ""}`}
              onClick={() => onTargetCloudChange(target.id)}
              title={target.subtitle}
              type="button"
            >
              {target.label}
            </button>
          ))}
        </div>

        {posture ? (
          <label className="replatforming-inline-field">
            <span>Account scope</span>
            <select
              aria-label="Filter migration estimate by account"
              className="popover-input mono"
              onChange={(event) => setAccountId(event.target.value)}
              value={accountId}
            >
              <option value="">All accounts ({posture.byAccount.length})</option>
              {posture.byAccount.map((acct) => (
                <option key={`${acct.provider}:${acct.accountId}`} value={acct.accountId}>
                  {formatAccountDisplay(acct.accountId, acct.accountName).combined}
                </option>
              ))}
            </select>
          </label>
        ) : null}

        <label className="replatforming-toggle">
          <input
            checked={includeEphemeral}
            onChange={(event) => setIncludeEphemeral(event.target.checked)}
            type="checkbox"
          />
          <span>Include ephemeral sub-resources</span>
        </label>
      </div>

      {postureRes.error ? (
        <div className="replatforming-wb-error" role="alert">
          <span>{postureRes.error}</span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : postureRes.loading && !posture ? (
        <p className="empty" role="status">
          Computing migration readiness for {targetMeta.label}…
        </p>
      ) : posture ? (
        <>
          <StudioBentoStrip
            ariaLabel="Cloud migration readiness"
            tiles={[
              {
                id: "phase-1-codify",
                kicker: "Phase 1 · Codify rogue first",
                sub: "Non-IaC resources to import or retire before move",
                tone: "crit",
                value: fmt(posture.migrationReadiness.codifyFirstBlockers),
              },
              {
                id: "low-portable",
                kicker: "Low · Portable",
                sub: `${fmt(posture.migrationReadiness.portable.iacManaged)} IaC · ${fmt(posture.migrationReadiness.portable.rogue)} rogue`,
                tone: "teal",
                value: fmt(posture.migrationReadiness.portable.total),
              },
              {
                id: "medium-managed-swap",
                kicker: "Medium · Managed swap",
                sub: `${fmt(posture.migrationReadiness.managedEquivalent.iacManaged)} IaC · ${fmt(posture.migrationReadiness.managedEquivalent.rogue)} rogue`,
                tone: "violet",
                value: fmt(posture.migrationReadiness.managedEquivalent.total),
              },
              {
                id: "high-deep-lock-in",
                kicker: "High · Deep lock-in",
                sub: `${fmt(posture.migrationReadiness.deepCoupling.iacManaged)} IaC · ${fmt(posture.migrationReadiness.deepCoupling.rogue)} rogue`,
                tone: "ember",
                value: fmt(posture.migrationReadiness.deepCoupling.total),
              },
            ]}
          />

          <Panel title={`Two-phase roadmap → ${targetMeta.label}`} sub={targetMeta.subtitle}>
            <div className="replatforming-roadmap">
              <div className="replatforming-phase">
                <strong>Phase 1 · Close IaC &amp; Ownership Gaps</strong>
                <p>
                  {fmt(posture.summary.rogueActionableCount)} actionable cloud resources have no
                  Terraform, Terragrunt, Crossplane, or Kubernetes state link. Import active assets
                  into IaC (or retire unused ones) before cross-cloud cutover so nothing is
                  orphaned.
                </p>
              </div>
              <div className="replatforming-phase">
                <strong>Phase 2 · Translate IaC &amp; Replatform Services</strong>
                <p>
                  {fmt(posture.iacFootprint.terraformModules)} Terraform modules,{" "}
                  {fmt(posture.iacFootprint.terragruntConfigs)} Terragrunt configs,{" "}
                  {fmt(posture.iacFootprint.crossplaneXrds)} Crossplane XRDs, and{" "}
                  {fmt(posture.iacFootprint.kubernetesResources)} Kubernetes manifests anchor the
                  migration. Move portable Kubernetes/container workloads first, then swap managed
                  data/messaging services, and finally refactor IAM/serverless/event lock-in.
                </p>
              </div>
            </div>
          </Panel>

          <Panel
            title={`Resource-to-${targetMeta.label} substitution & effort matrix`}
            sub={`Showing ${rows.length} resource types with both IaC-managed and rogue counts`}
            action={
              <div className="replatforming-pill-group" role="group" aria-label="Portability tier">
                {(
                  [
                    ["all", "All tiers"],
                    ["portable", "Portable (Low)"],
                    ["managed_equivalent", "Managed swap (Med)"],
                    ["deep_coupling", "Deep lock-in (High)"],
                  ] as const
                ).map(([id, label]) => (
                  <button
                    key={id}
                    className={`replatforming-pill ${tierFilter === id ? "active" : ""}`}
                    onClick={() => setTierFilter(id)}
                    type="button"
                  >
                    {label}
                  </button>
                ))}
              </div>
            }
          >
            <div className="replatforming-table-wrap">
              <table className="tbl replatforming-table">
                <thead>
                  <tr>
                    <th>Source Resource Type</th>
                    <th>IaC Managed</th>
                    <th>Rogue (Non-IaC)</th>
                    <th>Target Equivalent</th>
                    <th>Effort</th>
                    <th>What It Takes</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => (
                    <tr key={`${row.provider}:${row.resourceType}`}>
                      <td>
                        <div className="mono" style={{ fontWeight: 600 }}>
                          {row.resourceType}
                        </div>
                        <div className="t-mut" style={{ fontSize: "0.74rem" }}>
                          {row.provider}
                          {row.ephemeral ? " · ephemeral" : ""}
                        </div>
                      </td>
                      <td className="mono">{fmt(row.managedByIac)}</td>
                      <td
                        className="mono"
                        style={{ color: row.rogueCount > 0 ? "var(--crit)" : undefined }}
                      >
                        {fmt(row.rogueCount)}
                      </td>
                      <td style={{ fontWeight: 600 }}>{row.targetEquivalent}</td>
                      <td>
                        <Badge
                          tone={
                            row.migrationEffort === "high"
                              ? "warn"
                              : row.migrationEffort === "low"
                                ? "teal"
                                : row.migrationEffort === "medium"
                                  ? "violet"
                                  : "neutral"
                          }
                        >
                          {row.migrationEffort}
                        </Badge>
                      </td>
                      <td style={{ maxWidth: 360 }}>{row.migrationNotes}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </Panel>
        </>
      ) : null}
    </div>
  );
}
