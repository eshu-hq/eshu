// pages/iac/IacWorkbenchTabs.tsx
// Tab bar for the /iac workbench (#12728): Resources (default, eagerly
// rendered so the inventory paints without a chunk round trip), Provider
// catalog, and Module catalog (both lazy, so their code stays out of the
// main bundle). Keyboard: ArrowLeft/ArrowRight wrap, Home/End jump; only the
// active tab is focusable and only it carries aria-controls, because only its
// panel is mounted.
import { lazy, Suspense, useRef } from "react";

import { IAC_TABS } from "./iacFilters";
import type { IacTab } from "./iacFilters";
import type { EshuApiClient } from "../../api/client";

const TerraformProvidersPanel = lazy(() => import("./TerraformProvidersPanel"));
const TerraformModulesPanel = lazy(() => import("./TerraformModulesPanel"));

export function IacWorkbenchTabs({
  client,
  onSelectTab,
  resources,
  tab,
}: {
  readonly client: EshuApiClient | undefined;
  readonly onSelectTab: (tab: IacTab) => void;
  readonly resources: React.ReactNode;
  readonly tab: IacTab;
}): React.JSX.Element {
  const tabRefs = useRef<Partial<Record<IacTab, HTMLButtonElement | null>>>({});

  const select = (next: IacTab, focus = false): void => {
    if (next !== tab) onSelectTab(next);
    if (focus) tabRefs.current[next]?.focus();
  };
  const onKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>): void => {
    const index = IAC_TABS.findIndex((entry) => entry.id === tab);
    const last = IAC_TABS.length - 1;
    const target =
      event.key === "ArrowRight"
        ? IAC_TABS[index === last ? 0 : index + 1]
        : event.key === "ArrowLeft"
          ? IAC_TABS[index <= 0 ? last : index - 1]
          : event.key === "Home"
            ? IAC_TABS[0]
            : event.key === "End"
              ? IAC_TABS[last]
              : undefined;
    if (target === undefined) return;
    event.preventDefault();
    select(target.id, true);
  };

  return (
    <section className="iac-tabs-shell mt">
      <div className="seg iac-tabs" role="tablist" aria-label="IaC workbench views">
        {IAC_TABS.map((entry) => (
          <button
            aria-controls={tab === entry.id ? `iac-panel-${entry.id}` : undefined}
            aria-selected={tab === entry.id}
            className={tab === entry.id ? "active" : ""}
            id={`iac-tab-${entry.id}`}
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
        aria-labelledby={`iac-tab-${tab}`}
        className="iac-tab-panel"
        id={`iac-panel-${tab}`}
        role="tabpanel"
      >
        {tab === "resources" ? (
          resources
        ) : (
          <Suspense
            fallback={
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Loading catalog view…</p>
              </div>
            }
          >
            {tab === "providers" ? (
              <TerraformProvidersPanel client={client} />
            ) : (
              <TerraformModulesPanel client={client} />
            )}
          </Suspense>
        )}
      </div>
    </section>
  );
}
