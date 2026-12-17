// pages/admin/AdminIdentityAccessPanel.tsx
// Admin -> Identity & Access (#4967/#4968, epic #4962 Wave 2/E-6): combines the
// live Bento security posture header with Providers (CRUD + Quick-Add catalog),
// Group -> role mappings, and Sign-in policy. This component is UX only; the
// server enforces authorization and the require_sso guardrail on every request.
import { useState } from "react";

import { AdminIdPGroupMappingsPanel } from "./AdminIdPGroupMappingsPanel";
import { AdminPostureStrip } from "./AdminPostureStrip";
import { AdminProvidersPanel } from "./AdminProvidersPanel";
import { SignInPolicyPanel } from "./SignInPolicyPanel";
import "./adminIdentityStudio.css";
import type { EshuApiClient } from "../../api/client";
import { Panel } from "../../components/atoms";

type IdentityAccessTab = "providers" | "group-mappings" | "sign-in-policy";

const TABS: readonly { readonly id: IdentityAccessTab; readonly label: string }[] = [
  { id: "providers", label: "Providers" },
  { id: "group-mappings", label: "Group → role mappings" },
  { id: "sign-in-policy", label: "Sign-in policy" },
];

function tabId(t: IdentityAccessTab): string {
  return `identity-access-tab-${t}`;
}

function panelId(t: IdentityAccessTab): string {
  return `identity-access-panel-${t}`;
}

export function AdminIdentityAccessPanel({
  client,
  baseUrl,
}: {
  readonly client?: EshuApiClient;
  readonly baseUrl?: string;
}): React.JSX.Element {
  const [tab, setTab] = useState<IdentityAccessTab>("providers");
  const [postureRefreshKey, setPostureRefreshKey] = useState(0);

  return (
    <Panel title="Identity & Access" className="identity-access-panel">
      <AdminPostureStrip client={client} refreshKey={postureRefreshKey} />
      <div className="seg admin-ia-seg" role="tablist" aria-label="Identity & Access sections">
        {TABS.map((t) => (
          <button
            key={t.id}
            id={tabId(t.id)}
            type="button"
            role="tab"
            aria-selected={tab === t.id}
            aria-controls={panelId(t.id)}
            className={tab === t.id ? "active" : ""}
            onClick={() => setTab(t.id)}
          >
            {t.label}
          </button>
        ))}
      </div>
      <div
        id={panelId(tab)}
        className="identity-access-tab-panel"
        role="tabpanel"
        aria-labelledby={tabId(tab)}
      >
        {tab === "providers" ? (
          <AdminProvidersPanel
            client={client}
            baseUrl={baseUrl}
            onMutated={() => setPostureRefreshKey((k) => k + 1)}
          />
        ) : null}
        {tab === "group-mappings" ? <AdminIdPGroupMappingsPanel client={client} /> : null}
        {tab === "sign-in-policy" ? (
          <SignInPolicyPanel
            client={client}
            onPolicyChanged={() => setPostureRefreshKey((k) => k + 1)}
          />
        ) : null}
      </div>
    </Panel>
  );
}
