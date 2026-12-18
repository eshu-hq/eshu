// pages/security/SecuritySourcePostureStrip.tsx
// Multi-source security command strip surfaced at the top of Security Command
// (Tab 1) so engineers immediately reach AWS Cloud Security, CVE / NVD / CISA
// KEV correlation, GitHub Dependabot & GHSA, EOL runtimes, and GitHub Code /
// Secret Scanning without firing competing supply-chain aggregate scans on Tab
// 1 mount (which would saturate narrow backend findings read pools).

import { Link } from "react-router";

import { Badge } from "../../components/atoms";

export interface SecuritySourcePostureStripProps {
  readonly cloudError?: string | null;
  readonly cloudLoading?: boolean;
  readonly cloudTotal: number | null;
  readonly onOpenSupplyChain: (subTab: "cve" | "dependabot" | "eol") => void;
}

export function SecuritySourcePostureStrip({
  cloudError,
  cloudLoading,
  cloudTotal,
  onOpenSupplyChain,
}: SecuritySourcePostureStripProps): React.JSX.Element {
  const cloudBadge = cloudError ? (
    <Badge tone="warn">unavailable</Badge>
  ) : cloudLoading || cloudTotal === null ? (
    <Badge tone="neutral">loading…</Badge>
  ) : (
    <Badge tone="teal">Active view</Badge>
  );
  const cloudVal =
    cloudError || cloudLoading || cloudTotal === null ? "—" : cloudTotal.toLocaleString();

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
          <Badge tone="neutral">CISA KEV · NVD · GHSA</Badge>
        </div>
        <div className="sec-source-val">CVE &amp; KEV</div>
        <div className="sec-source-sub">Reachable advisories &amp; exploit correlation</div>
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
          <Badge tone="neutral">Supply-chain alerts</Badge>
        </div>
        <div className="sec-source-val">Dependabot</div>
        <div className="sec-source-sub">Reconciled alerts &amp; EOL runtime inventory</div>
        <div className="sec-source-actions">
          <button
            className="link-btn"
            onClick={() => onOpenSupplyChain("dependabot")}
            type="button"
          >
            Open Dependabot alerts →
          </button>
          <button className="link-btn" onClick={() => onOpenSupplyChain("eol")} type="button">
            EOL runtimes →
          </button>
        </div>
      </div>

      <div className="sec-source-card">
        <div className="sec-source-top">
          <span className="sec-source-kicker">GitHub Code &amp; Secrets</span>
          <Badge tone="neutral">Repository alerts</Badge>
        </div>
        <div className="sec-source-val">AppSec</div>
        <div className="sec-source-sub">SAST code scanning &amp; secret detection</div>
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
