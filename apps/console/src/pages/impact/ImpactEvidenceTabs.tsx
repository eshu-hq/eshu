// pages/impact/ImpactEvidenceTabs.tsx
// Evidence tabs for the /impact workbench (#12722): Affected entities
// (default), Deployment chain, and Deployable-unit packet. The active tab is
// URL-owned (?tab=); each panel is lazy-loaded so only the opened tab's code
// is fetched. Keyboard: ArrowLeft/ArrowRight wrap, Home/End jump; only the
// active tab is focusable and only it carries aria-controls, because only its
// panel is mounted.
import { lazy, Suspense, useRef } from "react";

import type { DeployableUnitPacketPanelProps } from "./DeployableUnitPacketPanel";
import type { ImpactEvidenceTabProps } from "./ImpactAffectedPanel";
import { IMPACT_TABS, type ImpactTab } from "./impactQueryState";

const ImpactAffectedPanel = lazy(() => import("./ImpactAffectedPanel"));
const ImpactDeploymentTab = lazy(() => import("./ImpactDeploymentTab"));
const DeployableUnitPacketPanel = lazy(() => import("./DeployableUnitPacketPanel"));

export function ImpactEvidenceTabs({
  evidence,
  onSelectTab,
  packet,
  tab,
}: {
  readonly evidence: ImpactEvidenceTabProps;
  readonly onSelectTab: (tab: ImpactTab) => void;
  readonly packet: DeployableUnitPacketPanelProps;
  readonly tab: ImpactTab;
}): React.JSX.Element {
  const tabRefs = useRef<Partial<Record<ImpactTab, HTMLButtonElement | null>>>({});

  const select = (next: ImpactTab, focus = false): void => {
    if (next !== tab) onSelectTab(next);
    if (focus) tabRefs.current[next]?.focus();
  };
  const onKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>): void => {
    const index = IMPACT_TABS.findIndex((entry) => entry.id === tab);
    const last = IMPACT_TABS.length - 1;
    const target =
      event.key === "ArrowRight"
        ? IMPACT_TABS[index === last ? 0 : index + 1]
        : event.key === "ArrowLeft"
          ? IMPACT_TABS[index <= 0 ? last : index - 1]
          : event.key === "Home"
            ? IMPACT_TABS[0]
            : event.key === "End"
              ? IMPACT_TABS[last]
              : undefined;
    if (target === undefined) return;
    event.preventDefault();
    select(target.id, true);
  };

  return (
    <section className="impact-evidence mt">
      <div className="seg impact-tabs" role="tablist" aria-label="Impact evidence">
        {IMPACT_TABS.map((entry) => (
          <button
            aria-controls={tab === entry.id ? `impact-panel-${entry.id}` : undefined}
            aria-selected={tab === entry.id}
            className={tab === entry.id ? "active" : ""}
            id={`impact-tab-${entry.id}`}
            key={entry.id}
            onClick={() => select(entry.id)}
            onKeyDown={onKeyDown}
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
      <div
        aria-labelledby={`impact-tab-${tab}`}
        className="impact-tab-panel"
        id={`impact-panel-${tab}`}
        role="tabpanel"
      >
        <Suspense
          fallback={
            <div className="conn-state compact" role="status">
              <div aria-hidden className="conn-spinner" />
              <p>Loading evidence view...</p>
            </div>
          }
        >
          {tab === "affected" ? (
            <ImpactAffectedPanel {...evidence} />
          ) : tab === "deployment" ? (
            <ImpactDeploymentTab {...evidence} />
          ) : (
            <DeployableUnitPacketPanel {...packet} />
          )}
        </Suspense>
      </div>
    </section>
  );
}
