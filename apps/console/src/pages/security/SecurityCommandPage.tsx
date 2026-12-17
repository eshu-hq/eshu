// pages/security/SecurityCommandPage.tsx
// Unified Security Command Console (/security) housing all six locked views
// with URL-synced tab navigation and cross-view deep-linking.

import { useState } from "react";
import { useSearchParams } from "react-router";

import { SecurityCoverageTab } from "./SecurityCoverageTab";
import { SecurityEdgeSecretsTab } from "./SecurityEdgeSecretsTab";
import { SecurityRemediationTab } from "./SecurityRemediationTab";
import { SecuritySupplyChainTab } from "./SecuritySupplyChainTab";
import { SecurityToxicBlastTab } from "./SecurityToxicBlastTab";
import { SecurityTriageTab } from "./SecurityTriageTab";
import type { EshuApiClient } from "../../api/client";
import { clearSecurityCommandCache } from "../../api/securityCommandCache";
import type { SecurityTabId } from "../../api/securityCommandTypes";
import { Badge } from "../../components/atoms";
import { StudioHeader } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import "./securityCommand.css";

export interface SecurityCommandPageProps {
  readonly client: EshuApiClient | undefined;
}

const TABS: readonly { readonly id: SecurityTabId; readonly label: string }[] = [
  { id: "triage", label: "1 · Command & Triage" },
  { id: "toxic", label: "2 · Toxic & Blast Radius" },
  { id: "remediation", label: "3 · Remediation Workbook" },
  { id: "supply-chain", label: "4 · CVE, Dependabot & EOL" },
  { id: "edge", label: "5 · Network, Edge & Secrets" },
  { id: "coverage", label: "6 · Coverage & Collectors" },
];

function parseTab(raw: string | null): SecurityTabId {
  return TABS.some((t) => t.id === raw) ? (raw as SecurityTabId) : "triage";
}

export function SecurityCommandPage({ client }: SecurityCommandPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const [refreshNonce, setRefreshNonce] = useState<number>(0);
  const activeTab = parseTab(searchParams.get("tab"));
  const hostParam = searchParams.get("host") ?? undefined;
  const cveParam = searchParams.get("cve") ?? undefined;
  const accountParam = searchParams.get("account") ?? undefined;
  const queryParam = searchParams.get("q") ?? undefined;
  const viewParam = searchParams.get("view") ?? undefined;
  const initialSupplySubTab = viewParam === "dependabot" || viewParam === "eol" ? viewParam : "cve";

  function handleRefresh(): void {
    clearSecurityCommandCache(client);
    setRefreshNonce((n) => n + 1);
  }

  function selectTab(next: SecurityTabId, extra: Record<string, string | undefined> = {}): void {
    const nextParams = new URLSearchParams();
    nextParams.set("tab", next);
    for (const [k, v] of Object.entries(extra)) {
      if (v) nextParams.set(k, v);
    }
    setSearchParams(nextParams);
  }

  return (
    <div className="page sec-page">
      <StudioHeader
        actions={
          client ? (
            <div className="sec-toolbar">
              <button
                type="button"
                className="sec-btn"
                title="Clear 30s tab cache and reload live data"
                onClick={handleRefresh}
              >
                Refresh data
              </button>
            </div>
          ) : undefined
        }
        badge={
          <Badge tone={client ? "teal" : "warn"}>
            {client ? "6 workbenches unified" : "connect live API"}
          </Badge>
        }
        description="Unified cloud triage, 7-section host blast radius, remediation workbook export, CVE & Dependabot supply-chain correlation, network/edge posture, and collector coverage."
        eyebrow="Security · Command Center"
        title="Security Command"
      />

      <nav className="sec-tabs" role="tablist" aria-label="Security Command views">
        {TABS.map((tab) => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={activeTab === tab.id}
            className={`sec-tab ${activeTab === tab.id ? "active" : ""}`}
            onClick={() => selectTab(tab.id)}
          >
            {tab.label}
          </button>
        ))}
      </nav>

      {!client ? (
        <div className="sec-banner" role="status">
          Connect to a live Eshu API or Demo mode to inspect security posture.
        </div>
      ) : activeTab === "triage" ? (
        <SecurityTriageTab
          key={`triage-${refreshNonce}`}
          client={client}
          initialAccount={accountParam}
          initialQuery={queryParam}
          onInspectHost={(hostId) => selectTab("toxic", { host: hostId })}
          onInspectRemediation={(acct) => selectTab("remediation", { account: acct })}
          onInspectCve={(cveId) => selectTab("supply-chain", { cve: cveId })}
          onOpenSupplyChain={(subTab) => selectTab("supply-chain", { view: subTab })}
        />
      ) : activeTab === "toxic" ? (
        <SecurityToxicBlastTab
          key={`toxic-${refreshNonce}`}
          client={client}
          initialHostId={hostParam}
        />
      ) : activeTab === "remediation" ? (
        <SecurityRemediationTab
          key={`remediation-${refreshNonce}`}
          client={client}
          initialAccount={accountParam}
          onInspectHost={(hostId) => selectTab("toxic", { host: hostId })}
        />
      ) : activeTab === "supply-chain" ? (
        <SecuritySupplyChainTab
          key={`supply-chain-${refreshNonce}-${initialSupplySubTab}`}
          client={client}
          initialCveId={cveParam}
          initialSubTab={initialSupplySubTab}
          onInspectTriageCve={(cveId) => selectTab("triage", { q: cveId })}
          onInspectHost={(hostId) => selectTab("toxic", { host: hostId })}
        />
      ) : activeTab === "edge" ? (
        <SecurityEdgeSecretsTab
          key={`edge-${refreshNonce}-${queryParam}`}
          client={client}
          initialQuery={queryParam}
          onInspectHost={(hostId) => selectTab("toxic", { host: hostId })}
        />
      ) : (
        <SecurityCoverageTab key={`coverage-${refreshNonce}`} client={client} />
      )}
    </div>
  );
}
