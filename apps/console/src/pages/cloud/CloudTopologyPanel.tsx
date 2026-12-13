// pages/cloud/CloudTopologyPanel.tsx
// Topology tab of the Cloud workbench (#12705): the Account -> Region ->
// Family -> Resource layered graph for one bounded keyset page in the applied
// filter scope. It is lazy-loaded by the shell so this view's code stays out
// of the initial /cloud load. Families are derived from resource_type.
import { useState } from "react";

import { accountRollups, cloudNetworkGraph } from "./cloudFamilies";
import type { CloudFilters } from "./cloudFilters";
import { CloudLoading, CloudPagerBar } from "./CloudPagerBar";
import { useCloudResourcePager } from "./useCloudResourcePager";
import type { EshuApiClient } from "../../api/client";
import { FreshDot, Panel, TruthChip } from "../../components/atoms";
import { GraphCanvas } from "../../components/GraphCanvas";
import { uiFresh, uiTruth } from "../../console/types";

export default function CloudTopologyPanel({
  client,
  filters,
  filterKey,
}: {
  readonly client?: EshuApiClient;
  readonly filters: CloudFilters;
  readonly filterKey: string;
}): React.JSX.Element {
  const pager = useCloudResourcePager(client, filters, filterKey);
  const [account, setAccount] = useState("");
  const page = pager.page;
  const rows = page?.rows ?? [];
  const accounts = accountRollups(rows);
  const selectedAccount = accounts.some((a) => a.id === account)
    ? account
    : (accounts[0]?.id ?? "");
  const graph = cloudNetworkGraph(rows, selectedAccount);

  return (
    <div className="cloud-topology">
      {accounts.length > 1 ? (
        <div className="seg branch-seg cloud-accounts" role="group" aria-label="Topology account">
          {accounts.map((entry) => (
            <button
              key={entry.id}
              type="button"
              className={selectedAccount === entry.id ? "active" : ""}
              aria-pressed={selectedAccount === entry.id}
              onClick={() => setAccount(entry.id)}
            >
              {entry.id} · {entry.count}
            </button>
          ))}
        </div>
      ) : null}
      <Panel
        className="flush"
        title="Network topology"
        sub={`Account → region → family → resources · ${selectedAccount || "no account"} · page ${pager.pageNumber}`}
        action={
          page ? (
            <div className="row cloud-truth">
              <TruthChip level={uiTruth(page.truth.level)} />
              <FreshDot state={uiFresh(page.truth.freshness)} />
            </div>
          ) : null
        }
      >
        {pager.loading ? (
          <CloudLoading label="Loading cloud topology…" />
        ) : graph.nodes.length > 0 ? (
          <GraphCanvas graph={graph} layout="layered" height={520} />
        ) : (
          <p className="empty">
            {!client
              ? "Connect to an Eshu API to view cloud topology."
              : pager.error !== null
                ? `Failed to load: ${pager.error}`
                : "No cloud resources match this scope."}
          </p>
        )}
      </Panel>
      <CloudPagerBar
        pager={pager}
        count={page?.count ?? null}
        more={page?.truncated ?? false}
        label="Topology"
      />
    </div>
  );
}
