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
import { demoApiBaseUrl } from "../api/demoFixtures";
import {
  ADMIN_PANEL_FAMILY,
  isPermissionCatalogEnforced,
  visibleAdminPanels,
} from "../auth/capabilityAccess";
import { Badge } from "../components/atoms";
import { StudioBentoStrip, StudioHeader, type StudioBentoTile } from "../components/studio";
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

  const catalogEnforced = isPermissionCatalogEnforced(auth);
  const familyCount = new Set([...visible].map((key) => ADMIN_PANEL_FAMILY[key])).size;
  const isDemo =
    baseUrl !== undefined && baseUrl.replace(/\/+$/, "") === demoApiBaseUrl.replace(/\/+$/, "");

  const scopeValue = auth?.all_scopes
    ? "Full scope"
    : catalogEnforced
      ? `${familyCount} ${familyCount === 1 ? "family" : "families"}`
      : "Session";
  const scopeSub = auth?.all_scopes
    ? "all admin families"
    : catalogEnforced
      ? "catalog enforced"
      : "capability-checked";

  const hasExplicitGrant = Boolean(auth?.all_scopes) || (catalogEnforced && tabs.length > 0);

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "admin-sections",
      kicker: auth?.all_scopes || catalogEnforced ? "Authorized sections" : "Visible sections",
      value: String(tabs.length),
      sub:
        tabs.length === 0
          ? "no admin grants"
          : `${tabs.length} workbench ${tabs.length === 1 ? "section" : "sections"}`,
      tone: hasExplicitGrant ? "teal" : "neutral",
    },
    {
      id: "admin-scope",
      kicker: "Permission gates",
      value: scopeValue,
      sub: scopeSub,
      tone: auth?.all_scopes || (catalogEnforced && familyCount > 0) ? "violet" : "neutral",
    },
    {
      id: "admin-connection",
      kicker: "Connection",
      value: !client ? "Disconnected" : isDemo ? "Demo fixtures" : "Connected",
      sub: !client ? "live API required" : isDemo ? "local preview data" : "server-enforced RBAC",
      tone: client && !isDemo ? "teal" : "neutral",
    },
    {
      id: "admin-secrets",
      kicker: "Secret handling",
      value: "Metadata only",
      sub: "secrets never rendered",
      tone: "neutral",
    },
  ];

  const headerBadge = !client ? (
    <Badge tone="neutral">Disconnected</Badge>
  ) : isDemo ? (
    <Badge tone="neutral">Demo fixtures</Badge>
  ) : tabs.length === 0 ? (
    <Badge tone="neutral">No grants</Badge>
  ) : (
    <Badge tone={hasExplicitGrant ? "teal" : "neutral"}>
      {tabs.length} {tabs.length === 1 ? "section" : "sections"}
    </Badge>
  );

  return (
    <section className="page page-shell identity-shell">
      <StudioHeader
        eyebrow="GOVERNANCE · ADMIN"
        title="Admin"
        badge={headerBadge}
        description="Capability-aware admin workbench. The server enforces authorization on every request; this surface renders metadata only and never exposes secrets."
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Admin governance posture" tiles={postureTiles} />
      </div>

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
