// pages/AdminPage.tsx
// Console admin UX (issue #3703, #3462 criterion #4): a capability-aware
// tabbed admin workbench covering Identity & Access (providers, group mappings,
// sign-in policy — #4967), Users & Roles (invitations, role assignments, roles
// & grants), API tokens, Audit, and Evidence bundle (#4045).
//
// Each tab mounts lazily only when selected, avoiding a 10-request fan-out on
// initial /admin load while preserving per-panel permission-family gating via
// visibleAdminPanels (auth/capabilityAccess.ts).
import { lazy, Suspense, useMemo, useState } from "react";

import type { BrowserSessionAuth, EshuApiClient } from "../api/client";
import { visibleAdminPanels } from "../auth/capabilityAccess";
import { AdminAssignmentsPanel } from "./admin/AdminAssignmentsPanel";
import { AdminAuditPanel } from "./admin/AdminAuditPanel";
import { AdminInvitationsPanel } from "./admin/AdminInvitationsPanel";
import { AdminRolesPanel } from "./admin/AdminRolesPanel";
import { AdminTokensPanel } from "./admin/AdminTokensPanel";
import { EvidenceBundlePanel } from "./admin/EvidenceBundlePanel";
import "./liveInventory.css";
import "./adminPage.css";

const AdminIdentityAccessPanel = lazy(() =>
  import("./admin/AdminIdentityAccessPanel").then((m) => ({ default: m.AdminIdentityAccessPanel })),
);

type AdminTabId = "identityAccess" | "accessRoles" | "tokens" | "audit" | "evidenceBundle";

interface AdminTabDef {
  readonly id: AdminTabId;
  readonly label: string;
}

export function AdminPage({
  client,
  baseUrl,
  auth,
}: {
  readonly client?: EshuApiClient;
  readonly baseUrl?: string;
  readonly auth?: BrowserSessionAuth | null;
}): React.JSX.Element {
  const visible = visibleAdminPanels(auth);
  const tabs = useMemo<readonly AdminTabDef[]>(() => {
    const list: AdminTabDef[] = [];
    if (visible.has("identityAccess")) {
      list.push({ id: "identityAccess", label: "Identity & Access" });
    }
    if (visible.has("invitations") || visible.has("assignments") || visible.has("roles")) {
      list.push({ id: "accessRoles", label: "Users & Roles" });
    }
    if (visible.has("tokens")) {
      list.push({ id: "tokens", label: "API tokens" });
    }
    if (visible.has("audit")) {
      list.push({ id: "audit", label: "Audit" });
    }
    if (visible.has("evidenceBundle")) {
      list.push({ id: "evidenceBundle", label: "Evidence bundle" });
    }
    return list;
  }, [visible]);

  const [selectedTab, setSelectedTab] = useState<AdminTabId>("identityAccess");
  const activeTab: AdminTabId | null = tabs.some((t) => t.id === selectedTab)
    ? selectedTab
    : (tabs[0]?.id ?? null);

  return (
    <section className="page-shell">
      <h1>Admin</h1>
      <p className="admin-subtitle">
        Capability-aware admin workbench. The server enforces authorization on every request; this
        surface renders metadata only and never exposes secrets.
      </p>

      {tabs.length > 0 ? (
        <>
          {tabs.length > 1 ? (
            <div className="admin-tabs" role="tablist" aria-label="Admin sections">
              {tabs.map((tab) => {
                const selected = activeTab === tab.id;
                return (
                  <button
                    key={tab.id}
                    id={`admin-tab-${tab.id}`}
                    role="tab"
                    type="button"
                    aria-selected={selected}
                    aria-controls={`admin-panel-${tab.id}`}
                    className={`admin-tab${selected ? " active" : ""}`}
                    onClick={() => setSelectedTab(tab.id)}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
          ) : null}

          <div
            className="panel-grid"
            id={activeTab ? `admin-panel-${activeTab}` : undefined}
            role={tabs.length > 1 ? "tabpanel" : undefined}
            aria-labelledby={tabs.length > 1 && activeTab ? `admin-tab-${activeTab}` : undefined}
          >
            {activeTab === "identityAccess" ? (
              <Suspense
                fallback={
                  <section className="panel identity-access-panel">
                    <p className="empty-note">Loading Identity &amp; Access…</p>
                  </section>
                }
              >
                <AdminIdentityAccessPanel client={client} baseUrl={baseUrl} />
              </Suspense>
            ) : null}

            {activeTab === "accessRoles" ? (
              <>
                {visible.has("invitations") ? <AdminInvitationsPanel client={client} /> : null}
                {visible.has("assignments") ? <AdminAssignmentsPanel client={client} /> : null}
                {visible.has("roles") ? <AdminRolesPanel client={client} /> : null}
              </>
            ) : null}

            {activeTab === "tokens" ? <AdminTokensPanel client={client} /> : null}
            {activeTab === "audit" ? <AdminAuditPanel client={client} /> : null}
            {activeTab === "evidenceBundle" ? <EvidenceBundlePanel client={client} /> : null}
          </div>
        </>
      ) : null}
    </section>
  );
}
