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
  readonly cloudTotal: number;
  readonly onOpenSupplyChain: (subTab: "cve" | "dependabot") => void;
}

interface MultiSourcePosture {
  readonly cveCount: number;
  readonly dependabotMatched: number;
  readonly dependabotTotal: number;
  readonly kevCount: number;
}

export function SecuritySourcePostureStrip({
  client,
  cloudTotal,
  onOpenSupplyChain,
}: SecuritySourcePostureStripProps): React.JSX.Element {
  const posture = useAsyncResource<MultiSourcePosture>(
    async () => {
      const [supply, dependabot] = await Promise.all([
        loadSupplyChainWorkspace(client!, "precise").catch(() => null),
        loadDependabotReconciliations(client!).catch(() => null),
      ]);
      const depRows = dependabot?.rows ?? [];
      const matched = depRows.filter((row) => row.reconciliation_status === "matched").length;
      return {
        cveCount: supply?.cves.length ?? 0,
        dependabotMatched: matched,
        dependabotTotal: depRows.length,
        kevCount: supply?.kevFindings.length ?? 0,
      };
    },
    [client],
    {
      enabled: Boolean(client),
      fallbackError: "",
      initialLoading: false,
    },
  );

  const data = posture.data;

  return (
    <section
      aria-label="Multi-source security posture"
      className="sec-sources-strip"
      data-testid="sec-sources-strip"
    >
      <div className="sec-source-card sec-source-card-active">
        <div className="sec-source-top">
          <span className="sec-source-kicker">AWS Cloud Security</span>
          <Badge tone="teal">Active view</Badge>
        </div>
        <div className="sec-source-val">{cloudTotal.toLocaleString()}</div>
        <div className="sec-source-sub">GuardDuty · Inspector2 · Security Hub</div>
      </div>

      <div className="sec-source-card">
        <div className="sec-source-top">
          <span className="sec-source-kicker">CVE · NVD · Advisories</span>
          <Badge tone={data && data.kevCount > 0 ? "crit" : "neutral"}>
            {data ? `${data.kevCount} CISA KEV` : "loading…"}
          </Badge>
        </div>
        <div className="sec-source-val">{data ? data.cveCount.toLocaleString() : "—"}</div>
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
          <Badge tone={data && data.dependabotTotal > 0 ? "warn" : "neutral"}>
            {data ? `${data.dependabotMatched} correlated` : "loading…"}
          </Badge>
        </div>
        <div className="sec-source-val">{data ? data.dependabotTotal.toLocaleString() : "—"}</div>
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
          <Link className="sec-source-link" to="/findings?tab=code-scanning">
            Code scanning →
          </Link>
          <Link className="sec-source-link" to="/findings?tab=secret-scanning">
            Secret scanning →
          </Link>
        </div>
      </div>
    </section>
  );
}
