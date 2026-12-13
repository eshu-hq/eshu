// pages/IacPage.tsx
// IaC & Terraform catalog workbench (#12728). Three views share one page:
//   - Resources: the Terraform/IaC inventory from GET /api/v0/iac/resources
//     (all five kinds), with URL-owned filters, keyset paging, and an
//     inspector rail with evidence-gated pivots.
//   - Provider catalog: GET /api/v0/terraform/providers declarations, version
//     skew comparison, and grouped rollups.
//   - Module catalog: GET /api/v0/terraform/modules declarations, consumer
//     counts, resolved internal repositories, and blast-radius pivots.
// The active view is ?tab= (omitted for Resources, so existing /iac links keep
// their exact URLs). Every live read goes through useKeysetPager, so requests
// are aborted on filter change, on leaving live mode, and on unmount, with no
// raw effects in this page. Demo fixtures stay local for Resources; truth and
// freshness come from each response envelope.
import { useMemo } from "react";
import { useSearchParams } from "react-router";

import type { IacTab } from "./iac/iacFilters";
import { iacSearchWithTab, iacTabFromSearch, iacViewFromSearch } from "./iac/iacFilters";
import { IacResourcesTab } from "./iac/IacResourcesTab";
import { IacWorkbenchTabs } from "./iac/IacWorkbenchTabs";
import type { EshuApiClient } from "../api/client";
import type { ConsoleModel } from "../console/types";
import "./liveInventory.css";
import "./iac/iacWorkbench.css";

export function IacPage({
  model,
  client,
  sourceLabel = "live",
}: {
  readonly model: ConsoleModel;
  readonly client?: EshuApiClient;
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const applied = useMemo(() => iacViewFromSearch(searchParams), [searchParams]);
  const tab = iacTabFromSearch(searchParams);

  const selectTab = (next: IacTab): void => {
    setSearchParams(iacSearchWithTab(searchParams, next));
  };

  return (
    <div className="page iac-page">
      <div className="page-intro">
        <h2>IaC Inventory</h2>
        <p>
          Terraform resources, modules, data sources, state resources, and backends from{" "}
          <span className="mono">GET /api/v0/iac/resources</span>. Filter by type, name, provider,
          or module, or open the provider and module catalogs for version skew and consumers.
        </p>
      </div>
      <IacWorkbenchTabs
        client={client}
        onSelectTab={selectTab}
        tab={tab}
        resources={
          <IacResourcesTab
            applied={applied}
            client={client}
            model={model}
            searchParams={searchParams}
            setSearchParams={setSearchParams}
            sourceLabel={sourceLabel}
          />
        }
      />
    </div>
  );
}
