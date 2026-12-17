// pages/security/SecuritySourcePostureStrip.tsx
// Multi-source security posture strip surfaced at the top of Security Command
// (Tab 1) so engineers immediately see CVE / NVD, CISA KEV, GitHub Security
// Advisories (GHSA) & Dependabot, and GitHub Code/Secret Scanning alongside
// AWS Cloud findings (GuardDuty, Inspector2, Security Hub).

import { Link } from "react-router";

import type { EshuApiClient } from "../../api/client";
import { loadDependabotReconciliations, loadSupplyChainWorkspace } from "../../api/securityCommand";
import { Badge } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface SecuritySourcePostureStripProps {
  readonly client: EshuApiClient | undefined;
  readonly cloudError?: string | null;
  readonly cloudLoading?: boolean;
  readonly cloudTotal: number | null;
  readonly onOpenSupplyChain: (subTab: "cve" | "dependabot") => void;
}

type SupplyPosture =
  | {
      readonly cveCount: number | null;
      readonly kevCount: number | null;
      readonly kevTruncated: boolean;
      readonly status: "ready";
    }
  | { readonly status: "unavailable" };

type DependabotPosture =
  | { readonly status: "ready"; readonly matched: number; readonly total: number }
  | { readonly status: "unavailable" };

interface MultiSourcePosture {
  readonly dependabot: DependabotPosture;
  readonly supply: SupplyPosture;
}

const CVE_SAMPLE_LIMIT = 100;
const KEV_SAMPLE_LIMIT = 100;

export function SecuritySourcePostureStrip({
  client,
  cloudError,
  cloudLoading,
  cloudTotal,
  onOpenSupplyChain,
}: SecuritySourcePostureStripProps): React.JSX.Element {
  const posture = useAsyncResource<MultiSourcePosture>(
    async () => {
      const [supplyRes, dependabotRes] = await Promise.allSettled([
        loadSupplyChainWorkspace(client!, "precise"),
        loadDependabotReconciliations(client!),
      ]);
      const supply: SupplyPosture =
        supplyRes.status === "fulfilled" &&
        !(supplyRes.value.cveUnavailable && supplyRes.value.kevUnavailable)
          ? {
              cveCount: supplyRes.value.cveUnavailable ? null : supplyRes.value.cves.length,
              kevCount: supplyRes.value.kevUnavailable ? null : supplyRes.value.kevFindings.length,
              kevTruncated: Boolean(supplyRes.value.kevTruncated),
              status: "ready",
            }
          : { status: "unavailable" };
      const dependabot: DependabotPosture =
        dependabotRes.status === "fulfilled" && !dependabotRes.value.countUnavailable
          ? {
              matched: dependabotRes.value.matched,
              status: "ready",
              total: dependabotRes.value.total,
            }
          : { status: "unavailable" };
      return { dependabot, supply };
    },
    [client],
    {
      enabled: Boolean(client),
      fallbackError: "",
      initialLoading: Boolean(client),
    },
  );

  const data = posture.data;
  const supply = data?.supply;
  const dependabot = data?.dependabot;

  const cloudBadge = cloudError ? (
    <Badge tone="warn">unavailable</Badge>
  ) : cloudLoading || cloudTotal === null ? (
    <Badge tone="neutral">loading…</Badge>
  ) : (
    <Badge tone="teal">Active view</Badge>
  );
  const cloudVal =
    cloudError || cloudLoading || cloudTotal === null ? "—" : cloudTotal.toLocaleString();

  const supplyBadge =
    !supply || posture.loading ? (
      <Badge tone="neutral">loading…</Badge>
    ) : supply.status === "unavailable" ? (
      <Badge tone="warn">unavailable</Badge>
    ) : supply.kevCount === null ? (
      <Badge tone="warn">KEV unavailable</Badge>
    ) : (
      <Badge tone={supply.kevCount > 0 ? "crit" : "neutral"}>
        {supply.kevTruncated || supply.kevCount >= KEV_SAMPLE_LIMIT
          ? `${supply.kevCount}+ CISA KEV`
          : `${supply.kevCount} CISA KEV`}
      </Badge>
    );
  const supplyVal =
    !supply || posture.loading || supply.status === "unavailable" || supply.cveCount === null
      ? "—"
      : supply.cveCount >= CVE_SAMPLE_LIMIT
        ? `${CVE_SAMPLE_LIMIT}+`
        : supply.cveCount.toLocaleString();
  const supplySub =
    supply?.status === "unavailable"
      ? "Supply-chain read unavailable"
      : supply?.status === "ready" && supply.cveCount === null
        ? "CVE inventory unavailable"
        : "Top 100 CVEs · KEV sample";

  const dependabotBadge =
    !dependabot || posture.loading ? (
      <Badge tone="neutral">loading…</Badge>
    ) : dependabot.status === "unavailable" ? (
      <Badge tone="warn">unavailable</Badge>
    ) : (
      <Badge tone={dependabot.total > 0 ? "warn" : "neutral"}>
        {dependabot.matched.toLocaleString()} correlated
      </Badge>
    );
  const dependabotVal =
    !dependabot || posture.loading || dependabot.status === "unavailable"
      ? "—"
      : dependabot.total.toLocaleString();

  return (
    <section
      aria-label="Multi-source security posture"
      className="sec-sources-strip"
      data-testid="sec-sources-strip"
    >
      <div className="sec-source-card sec-source-card-active">
        <div className="sec-source-top">
          <span className="sec-source-kicker">AWS Cloud Security</span>
          {cloudBadge}
        </div>
        <div className="sec-source-val">{cloudVal}</div>
        <div className="sec-source-sub">GuardDuty · Inspector2 · Security Hub</div>
      </div>

      <div className="sec-source-card">
        <div className="sec-source-top">
          <span className="sec-source-kicker">CVE · NVD · Advisories</span>
          {supplyBadge}
        </div>
        <div className="sec-source-val">{supplyVal}</div>
        <div className="sec-source-sub">{supplySub}</div>
        <div className="sec-source-actions">
          <button className="link-btn" onClick={() => onOpenSupplyChain("cve")} type="button">
            CVE &amp; KEV correlation →
          </button>
          <Link className="sec-source-link" to="/vulnerabilities">
            NVD / GHSA catalog →
          </Link>
        </div>
      </div>

      <div className="sec-source-card">
        <div className="sec-source-top">
          <span className="sec-source-kicker">GitHub Dependabot &amp; GHSA</span>
          {dependabotBadge}
        </div>
        <div className="sec-source-val">{dependabotVal}</div>
        {dependabot?.status === "unavailable" ? (
          <div className="sec-source-sub">Dependabot read unavailable</div>
        ) : null}
        <div className="sec-source-actions">
          <button
            className="link-btn"
            onClick={() => onOpenSupplyChain("dependabot")}
            type="button"
          >
            Open Dependabot alerts →
          </button>
        </div>
      </div>

      <div className="sec-source-card">
        <div className="sec-source-top">
          <span className="sec-source-kicker">GitHub Code &amp; Secrets</span>
          <Badge tone="neutral">Repository alerts</Badge>
        </div>
        <div className="sec-source-val">AppSec</div>
        <div className="sec-source-actions">
          <Link className="sec-source-link" to="/findings?tab=code">
            Code scanning →
          </Link>
          <Link className="sec-source-link" to="/findings?tab=secrets">
            Secret scanning →
          </Link>
        </div>
      </div>
    </section>
  );
}
