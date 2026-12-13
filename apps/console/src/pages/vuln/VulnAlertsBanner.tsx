// pages/vuln/VulnAlertsBanner.tsx
// Explicit disclosure banners for derived fallback, detail fetch errors,
// CISA KEV urgency, withdrawn advisories, and bounded 50-item truncation.

import type { VulnDetail } from "../../api/vulnerability";

function truncationDetails(detail: VulnDetail): string[] {
  const items: string[] = [];
  const t = detail.truncation;
  if (t.affectedPackagesTruncated) {
    items.push(
      `affected packages (${detail.packages.length} shown of ${t.affectedPackageCount ?? "50+"})`,
    );
  }
  if (t.affectedProductsTruncated) {
    items.push(
      `affected CPE products (${detail.affectedProducts.length} shown of ${t.affectedProductCount ?? "50+"})`,
    );
  }
  if (t.referencesTruncated) {
    items.push(`references (${detail.references.length} shown of ${t.referenceCount ?? "50+"})`);
  }
  if (t.evidenceFactIdsTruncated) {
    items.push(
      `evidence fact IDs (${detail.evidenceFactIds.length} shown of ${t.evidenceFactCount ?? "50+"})`,
    );
  }
  return items;
}

export function VulnAlertsBanner({
  detail,
  detailError,
  onRetryDetail,
}: {
  readonly detail: VulnDetail;
  readonly detailError: string | null;
  readonly onRetryDetail: () => void;
}): React.JSX.Element | null {
  const withdrawnSources = detail.sources.filter((s) => s.withdrawnAt !== null);
  const primaryKev = detail.kevEntries[0] ?? null;
  const truncatedSlices = detail.truncation.truncated ? truncationDetails(detail) : [];
  const hasAny =
    detail.provenance === "derived" ||
    detailError !== null ||
    primaryKev !== null ||
    withdrawnSources.length > 0 ||
    detail.truncation.truncated;

  if (!hasAny) return null;

  const isNotFound = detailError !== null && /404|not[_ ]found/i.test(detailError);

  return (
    <div className="vuln-alerts">
      {detail.provenance === "derived" ? (
        <div className="vuln-banner vuln-banner-info" role="status">
          <div>
            Extended advisory evidence (EPSS, CVSS vector, CWEs, references) is unavailable from{" "}
            <span className="mono">GET /api/v0/supply-chain/vulnerabilities/{"{id}"}</span>. Showing
            reachable impact facts from{" "}
            <span className="mono">GET /api/v0/supply-chain/impact/findings</span> until the
            vulnerability-intelligence collector populates this record.
            {detailError ? (
              <span className="vuln-banner-detail">
                {" "}
                ({isNotFound ? "Advisory record not found" : detailError})
              </span>
            ) : null}
          </div>
          {detailError ? (
            <button className="btn-ghost" onClick={onRetryDetail} type="button">
              Retry
            </button>
          ) : null}
        </div>
      ) : detailError ? (
        <div className="vuln-banner vuln-banner-warn" role="alert">
          <div>
            <strong>{isNotFound ? "Advisory not found" : "Advisory detail request error"}:</strong>{" "}
            {detailError}
          </div>
          <button className="btn-ghost" onClick={onRetryDetail} type="button">
            Retry
          </button>
        </div>
      ) : null}

      {primaryKev ? (
        <div className="vuln-banner vuln-banner-kev" role="alert">
          <div className="vuln-banner-stack">
            <strong>CISA Known Exploited Vulnerability (KEV)</strong>
            {primaryKev.requiredAction ? <p>{primaryKev.requiredAction}</p> : null}
            <div className="vuln-banner-meta mono">
              {primaryKev.dateAdded ? <span>Added: {primaryKev.dateAdded}</span> : null}
              {primaryKev.dueDate ? <span>Due: {primaryKev.dueDate}</span> : null}
              {primaryKev.knownRansomwareCampaignUse ? (
                <span>Ransomware use: {primaryKev.knownRansomwareCampaignUse}</span>
              ) : null}
            </div>
          </div>
        </div>
      ) : null}

      {withdrawnSources.length > 0 ? (
        <div className="vuln-banner vuln-banner-warn" role="status">
          <div className="vuln-banner-stack">
            <strong>Withdrawn advisory notice</strong>
            <p>
              Marked withdrawn by{" "}
              {withdrawnSources
                .map((s) => `${s.source} (${s.withdrawnAt ?? "withdrawn"})`)
                .join(", ")}
              .
            </p>
          </div>
        </div>
      ) : null}

      {detail.truncation.truncated ? (
        <div className="vuln-banner vuln-banner-info" role="status">
          <div className="vuln-banner-stack">
            <strong>Bounded response truncation (50-item API cap)</strong>
            <p>
              {truncatedSlices.length > 0
                ? `Truncated slices: ${truncatedSlices.join(" · ")}.`
                : "One or more nested advisory evidence lists exceeded the 50-item HTTP budget."}
            </p>
          </div>
        </div>
      ) : null}
    </div>
  );
}
