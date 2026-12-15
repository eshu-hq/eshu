// pages/AdminPage.tsx
// Console admin UX (issue #3703, #3462 criterion #4): a capability-aware
// tabbed admin workbench covering Identity & Access (providers, group mappings,
// sign-in policy — #4967), Users & Roles (invitations, role assignments, roles
// & grants), API tokens, Audit, and Evidence bundle (#4045).
//
// Each tab mounts lazily on first visit and stays mounted (hidden when
// inactive) so switching tabs never destroys a reveal-once service-principal
// token or an in-progress ProviderConfigDrawer, while still avoiding a
// 10-request fan-out on initial /admin load.
import { lazy, Suspense, useRef, useState } from "react";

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
  const tabs: AdminTabDef[] = [];
  if (visible.has("identityAccess")) {
    tabs.push({ id: "identityAccess", label: "Identity & Access" });
  }
  if (visible.has("invitations") || visible.has("assignments") || visible.has("roles")) {
    tabs.push({ id: "accessRoles", label: "Users & Roles" });
  }
  if (visible.has("tokens")) {
    tabs.push({ id: "tokens", label: "API tokens" });
  }
  if (visible.has("audit")) {
    tabs.push({ id: "audit", label: "Audit" });
  }
  if (visible.has("evidenceBundle")) {
    tabs.push({ id: "evidenceBundle", label: "Evidence bundle" });
  }

  const [selectedTab, setSelectedTab] = useState<AdminTabId>("identityAccess");
  const [visitedTabs, setVisitedTabs] = useState<ReadonlySet<AdminTabId>>(() => new Set());
  const tabRefs = useRef<Partial<Record<AdminTabId, HTMLButtonElement | null>>>({});

  const activeTab: AdminTabId | null = tabs.some((t) => t.id === selectedTab)
    ? selectedTab
    : (tabs[0]?.id ?? null);

  function selectTab(next: AdminTabId): void {
    setSelectedTab(next);
    setVisitedTabs((prev) => {
      if (prev.has(next) && (!activeTab || prev.has(activeTab))) return prev;
      const updated = new Set(prev);
      if (activeTab) updated.add(activeTab);
      updated.add(next);
      return updated;
    });
  }

  function handleTabKeyDown(event: React.KeyboardEvent<HTMLButtonElement>, index: number): void {
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % tabs.length;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + tabs.length) % tabs.length;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = tabs.length - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = tabs[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  function isMounted(id: AdminTabId): boolean {
    return activeTab === id || visitedTabs.has(id);
  }

  function renderTabContent(id: AdminTabId): React.JSX.Element | null {
    if (id === "identityAccess") {
      return (
        <Suspense
          fallback={
            <section className="panel identity-access-panel">
              <p className="empty-note">Loading Identity &amp; Access…</p>
            </section>
          }
        >
          <AdminIdentityAccessPanel client={client} baseUrl={baseUrl} />
        </Suspense>
      );
    }
    if (id === "accessRoles") {
      return (
        <>
          {visible.has("invitations") ? <AdminInvitationsPanel client={client} /> : null}
          {visible.has("assignments") ? <AdminAssignmentsPanel client={client} /> : null}
          {visible.has("roles") ? <AdminRolesPanel client={client} /> : null}
        </>
      );
    }
    if (id === "tokens") return <AdminTokensPanel client={client} />;
    if (id === "audit") return <AdminAuditPanel client={client} />;
    return <EvidenceBundlePanel client={client} />;
  }

  return (
    <section className="page-shell identity-shell">
      <h1>Admin</h1>
      <p className="admin-subtitle">
        Capability-aware admin workbench. The server enforces authorization on every request; this
        surface renders metadata only and never exposes secrets.
      </p>

      {tabs.length > 0 ? (
        <>
          {tabs.length > 1 ? (
            <div className="admin-tabs" role="tablist" aria-label="Admin sections">
              {tabs.map((tab, index) => {
                const selected = activeTab === tab.id;
                return (
                  <button
                    key={tab.id}
                    ref={(el) => {
                      tabRefs.current[tab.id] = el;
                    }}
                    id={`admin-tab-${tab.id}`}
                    role="tab"
                    type="button"
                    tabIndex={selected ? 0 : -1}
                    aria-selected={selected}
                    aria-controls={`admin-panel-${tab.id}`}
                    className={`admin-tab${selected ? " active" : ""}`}
                    onClick={() => selectTab(tab.id)}
                    onKeyDown={(e) => handleTabKeyDown(e, index)}
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>
          ) : null}

          {tabs.map((tab) => {
            const selected = activeTab === tab.id;
            const mounted = isMounted(tab.id);
            return (
              <div
                key={tab.id}
                className="panel-grid"
                id={`admin-panel-${tab.id}`}
                role={tabs.length > 1 ? "tabpanel" : undefined}
                aria-labelledby={tabs.length > 1 ? `admin-tab-${tab.id}` : undefined}
                hidden={!selected}
              >
                {mounted ? renderTabContent(tab.id) : null}
              </div>
            );
          })}
        </>
      ) : null}
    </section>
  );
}
