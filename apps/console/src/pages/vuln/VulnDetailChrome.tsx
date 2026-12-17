// pages/vuln/VulnDetailChrome.tsx
// Shared header, keyboard-accessible tablist, and unavailable/loading states
// for VulnDetailPage so the top-level shell stays compact (< 140 lines).

import { useRef, type KeyboardEvent } from "react";
import { Link } from "react-router";

import { VULN_DETAIL_TABS, type VulnDetailTab } from "./vulnTabState";
import type { VulnDetail } from "../../api/vulnerability";
import { FreshDot, TruthChip } from "../../components/atoms";
import { StudioHeader } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { uiFresh, uiTruth } from "../../console/types";

export function VulnDetailHeader({
  id,
  effective,
}: {
  readonly id: string;
  readonly effective: VulnDetail | null;
}): React.JSX.Element {
  return (
    <div className="vuln-detail-head-wrap">
      <div className="vuln-intro-links">
        <Link to="/vulnerabilities" className="link-btn">
          ← Vulnerabilities
        </Link>
        <Link to={`/security?tab=supply-chain&cve=${encodeURIComponent(id)}`} className="link-btn">
          Trace 6-stage correlation in Security Command →
        </Link>
      </div>
      <StudioHeader
        badge={
          effective?.provenance === "live" && effective.truth ? (
            <div className="vuln-truth-bar">
              <TruthChip level={uiTruth(effective.truth.level)} />
              <FreshDot state={uiFresh(effective.truth.freshness.state)} />
            </div>
          ) : undefined
        }
        description="Advisory detail with affected services joined from impact findings, 6-stage correlation, and source/CPE evidence."
        eyebrow="Security · Advisory Detail"
        title={id}
      />
    </div>
  );
}

export function VulnUnavailableState({
  detailError,
  canRetry,
  onRetry,
}: {
  readonly detailError: string | null;
  readonly canRetry: boolean;
  readonly onRetry: () => void;
}): React.JSX.Element {
  const isNotFound = detailError !== null && /404|not[_ ]found/i.test(detailError);
  return (
    <div className="conn-state">
      <h2>Advisory unavailable</h2>
      <p>
        {isNotFound
          ? "This advisory identifier was not found in the vulnerability evidence store."
          : "The vulnerability detail API did not return this advisory. It requires the vulnerability-intelligence collector and a live connection."}
      </p>
      {detailError ? <p className="vuln-unavailable-detail mono">{detailError}</p> : null}
      {canRetry ? (
        <button type="button" className="btn-ghost mt" onClick={onRetry}>
          Retry
        </button>
      ) : null}
    </div>
  );
}

export function VulnTabList({
  tab,
  onSelect,
}: {
  readonly tab: VulnDetailTab;
  readonly onSelect: (next: VulnDetailTab) => void;
}): React.JSX.Element {
  const tabRefs = useRef<Partial<Record<VulnDetailTab, HTMLButtonElement | null>>>({});

  const onTabKey = (event: KeyboardEvent<HTMLButtonElement>): void => {
    const index = VULN_DETAIL_TABS.findIndex((entry) => entry.id === tab);
    const last = VULN_DETAIL_TABS.length - 1;
    const nextIdx: Record<string, number> = {
      ArrowLeft: index === 0 ? last : index - 1,
      ArrowRight: index === last ? 0 : index + 1,
      End: last,
      Home: 0,
    };
    const targetIndex = nextIdx[event.key];
    if (targetIndex === undefined) return;
    event.preventDefault();
    const target = VULN_DETAIL_TABS[targetIndex];
    if (target) {
      onSelect(target.id);
      tabRefs.current[target.id]?.focus();
    }
  };

  return (
    <div aria-label="Vulnerability detail views" className="seg vuln-tabs" role="tablist">
      {VULN_DETAIL_TABS.map((entry) => (
        <button
          aria-controls={tab === entry.id ? `vuln-panel-${entry.id}` : undefined}
          aria-selected={tab === entry.id}
          className={tab === entry.id ? "active" : ""}
          id={`vuln-tab-${entry.id}`}
          key={entry.id}
          onClick={() => onSelect(entry.id)}
          onKeyDown={onTabKey}
          ref={(node) => {
            tabRefs.current[entry.id] = node;
          }}
          role="tab"
          tabIndex={tab === entry.id ? 0 : -1}
          type="button"
        >
          {entry.label}
        </button>
      ))}
    </div>
  );
}
