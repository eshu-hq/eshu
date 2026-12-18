// pages/CloudDriftPage.tsx
// Cloud & Terraform drift workbench (#12733). Three views share one page:
//   - Runtime & unmanaged (default): provider-neutral runtime drift, AWS
//     drift, unmanaged resources with import-plan context, the exact-resource
//     management explanation, and the inline drift evidence packet.
//   - Terraform config vs state: POST /api/v0/terraform/config-state-drift/
//     findings with an evidence-atom inspector (lazy).
//   - Evidence packet: GET /api/v0/investigations/drift/packet (lazy).
// The URL owns the applied state: ?tab= (omitted for the runtime view, so
// existing /cloud-drift?account_id=...&provider=aws links are unchanged) and
// the runtime scope keys. Every read goes through useAsyncResource, so the
// page has no raw effects; re-submitting unchanged filters bumps a retry
// counter instead of pushing a duplicate history entry.
import { startTransition, useMemo, useState } from "react";
import { useSearchParams } from "react-router";

import { EMPTY_FILTERS, filtersFromSearch, filtersKey, searchWithFilters } from "./CloudDriftQuery";
import type { DriftFilters } from "./CloudDriftQuery";
import { driftSearchWithTab, driftTabFromSearch } from "./drift/cloudDriftUrlState";
import type { CloudDriftTab } from "./drift/cloudDriftUrlState";
import { CloudDriftWorkbenchTabs } from "./drift/CloudDriftWorkbenchTabs";
import { RuntimeDriftTab } from "./drift/RuntimeDriftTab";
import type { EshuApiClient } from "../api/client";
import { StudioHeader } from "../components/studio";
import "../components/studio/studioPrimitives.css";
import "./liveInventory.css";
import "./drift/cloudDrift.css";

export type CloudDriftDemoDefaults = Partial<DriftFilters> & {
  readonly terraformScopeId?: string;
};

export function CloudDriftPage({
  client,
  demoDefaults,
}: {
  readonly client?: EshuApiClient;
  readonly demoDefaults?: CloudDriftDemoDefaults;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  // Demo defaults seed only the first view: once the user submits or resets,
  // the URL alone decides, so Reset stays empty even in demo mode.
  const [explicit, setExplicit] = useState(false);
  const [terraformExplicit, setTerraformExplicit] = useState(false);
  const [retry, setRetry] = useState(0);
  const tab = driftTabFromSearch(searchParams);
  const applied = useMemo(
    () => filtersFromSearch(searchParams, explicit ? undefined : demoDefaults),
    [searchParams, explicit, demoDefaults],
  );
  const appliedKey = filtersKey(applied);
  const [draft, setDraft] = useState<DriftFilters>(applied);
  const [draftKey, setDraftKey] = useState(appliedKey);
  if (draftKey !== appliedKey) {
    // Browser back/forward (or a submit) changed the applied scope: show it.
    setDraftKey(appliedKey);
    setDraft(applied);
  }

  const apply = (filters: DriftFilters, resetDraft = false): void => {
    const next = searchWithFilters(searchParams, filters);
    // React Router commits the URL in a transition; issuing the flag and
    // retry updates in the same transition makes all three land in one
    // render, so the results never remount once with the old scope.
    startTransition(() => {
      if (resetDraft) {
        setDraft(filters);
        setDraftKey(filtersKey(filters));
      }
      setExplicit(true);
      setRetry((current) => current + 1);
      if (next.toString() !== searchParams.toString()) setSearchParams(next);
    });
  };
  const reset = (): void => apply(EMPTY_FILTERS, true);
  const selectTab = (next: CloudDriftTab): void => {
    setSearchParams(driftSearchWithTab(searchParams, next));
  };

  return (
    <div className="page cloud-drift-page">
      <StudioHeader
        eyebrow="Infrastructure · Drift & Governance"
        title="Cloud Drift"
        description="Track runtime drift, unmanaged cloud resources, import-plan candidates, and Terraform config-vs-state drift across cloud scopes."
      />
      <CloudDriftWorkbenchTabs
        onSelectTab={selectTab}
        packet={{ applied, client }}
        tab={tab}
        terraform={{
          client,
          defaultScopeId: terraformExplicit ? "" : (demoDefaults?.terraformScopeId ?? ""),
          onExplicitChange: () => setTerraformExplicit(true),
          searchParams,
          setSearchParams,
        }}
        runtime={
          <RuntimeDriftTab
            applied={applied}
            client={client}
            draft={draft}
            onDraft={setDraft}
            onReset={reset}
            onSubmit={() => apply(draft)}
            runKey={`${appliedKey}#${retry}`}
          />
        }
      />
    </div>
  );
}
