// pages/drift/CloudDriftWorkbenchTabs.tsx
// Tab bar for the /cloud-drift workbench (#12733): Runtime & unmanaged
// (default, rendered eagerly so the existing drift tables paint without a
// chunk round trip), Terraform config vs state, and Evidence packet (both
// lazy, so their code stays out of the main bundle). Keyboard: ArrowLeft and
// ArrowRight wrap, Home and End jump; only the active tab is focusable and
// only it carries aria-controls, because only its panel is mounted.
import { lazy, Suspense, useRef } from "react";

import { CLOUD_DRIFT_TABS } from "./cloudDriftUrlState";
import type { CloudDriftTab } from "./cloudDriftUrlState";
import type { DriftPacketPanelProps } from "./DriftPacketPanel";
import type { TerraformConfigStateDriftPanelProps } from "./TerraformConfigStateDriftPanel";

const TerraformConfigStateDriftPanel = lazy(() => import("./TerraformConfigStateDriftPanel"));
const DriftPacketPanel = lazy(() => import("./DriftPacketPanel"));

export function CloudDriftWorkbenchTabs({
  onSelectTab,
  packet,
  runtime,
  tab,
  terraform,
}: {
  readonly onSelectTab: (tab: CloudDriftTab) => void;
  readonly packet: DriftPacketPanelProps;
  readonly runtime: React.ReactNode;
  readonly tab: CloudDriftTab;
  readonly terraform: TerraformConfigStateDriftPanelProps;
}): React.JSX.Element {
  const tabRefs = useRef<Partial<Record<CloudDriftTab, HTMLButtonElement | null>>>({});

  const select = (next: CloudDriftTab, focus = false): void => {
    if (next !== tab) onSelectTab(next);
    if (focus) tabRefs.current[next]?.focus();
  };
  const onKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>): void => {
    const index = CLOUD_DRIFT_TABS.findIndex((entry) => entry.id === tab);
    const last = CLOUD_DRIFT_TABS.length - 1;
    const target =
      event.key === "ArrowRight"
        ? CLOUD_DRIFT_TABS[index === last ? 0 : index + 1]
        : event.key === "ArrowLeft"
          ? CLOUD_DRIFT_TABS[index <= 0 ? last : index - 1]
          : event.key === "Home"
            ? CLOUD_DRIFT_TABS[0]
            : event.key === "End"
              ? CLOUD_DRIFT_TABS[last]
              : undefined;
    if (target === undefined) return;
    event.preventDefault();
    select(target.id, true);
  };

  return (
    <section className="drift-tabs-shell mt">
      <div className="seg drift-tabs" role="tablist" aria-label="Cloud drift workbench views">
        {CLOUD_DRIFT_TABS.map((entry) => (
          <button
            aria-controls={tab === entry.id ? `drift-panel-${entry.id}` : undefined}
            aria-selected={tab === entry.id}
            className={tab === entry.id ? "active" : ""}
            id={`drift-tab-${entry.id}`}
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
        aria-labelledby={`drift-tab-${tab}`}
        className="drift-tab-panel"
        id={`drift-panel-${tab}`}
        role="tabpanel"
      >
        {tab === "runtime" ? (
          runtime
        ) : (
          <Suspense
            fallback={
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Loading drift view…</p>
              </div>
            }
          >
            {tab === "terraform" ? (
              <TerraformConfigStateDriftPanel {...terraform} />
            ) : (
              <DriftPacketPanel {...packet} />
            )}
          </Suspense>
        )}
      </div>
    </section>
  );
}
