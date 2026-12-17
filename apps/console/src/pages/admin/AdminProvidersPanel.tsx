// pages/admin/AdminProvidersPanel.tsx
// Identity providers panel (#4967, consumes the #4966 DB-backed provider-config
// CRUD API): lists every configured OIDC/SAML/GitHub provider as branded
// card-styled rows with derived label, org chips, status pill, group-mapping
// count, relative secret-rotation time, and single-row Test / Enable / Edit /
// Disable actions, plus a Quick-Add template catalog (GitHub OAuth, Okta OIDC,
// Okta SAML 2.0, Custom OIDC) that opens ProviderConfigDrawer pre-configured.
import { useState, useCallback, lazy, Suspense } from "react";

import { fmt, fmtRelative, dash, shortId } from "./adminFormat";
import "./adminIdentityStudio.css";
import { loadIdPGroupMappings } from "../../api/adminConsole";
import {
  loadProviderConfigs,
  enableProviderConfig,
  disableProviderConfig,
  testProviderConfigConnection,
  deriveProviderLabel,
  toFormKind,
} from "../../api/adminProviderConfig";
import type {
  AdminProviderConfigItem,
  ProviderBrandPresetWrite,
  ProviderConfigFormKind,
} from "../../api/adminProviderConfig";
import type { EshuApiClient } from "../../api/client";
import { Panel, Badge } from "../../components/atoms";
import { useConfirm } from "../../components/useConfirm";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { ProviderBrandIcon } from "../ProviderBrandIcon";

const ProviderConfigDrawer = lazy(() =>
  import("./ProviderConfigDrawer").then((m) => ({ default: m.ProviderConfigDrawer })),
);

interface QuickTemplate {
  readonly id: string;
  readonly name: string;
  readonly tag: string;
  readonly desc: string;
  readonly kind: ProviderConfigFormKind;
  readonly brandPreset: ProviderBrandPresetWrite;
  readonly iconHint: string;
}

const QUICK_TEMPLATES: readonly QuickTemplate[] = [
  {
    id: "github",
    name: "GitHub OAuth",
    tag: "OAuth",
    desc: "Org-gated developer login in 60s",
    kind: "github",
    brandPreset: "github",
    iconHint: "github",
  },
  {
    id: "okta-oidc",
    name: "Okta · OIDC",
    tag: "Recommended",
    desc: "Auto-discovery + groups claim",
    kind: "oidc",
    brandPreset: "okta",
    iconHint: "okta",
  },
  {
    id: "okta-saml",
    name: "Okta · SAML 2.0",
    tag: "XML",
    desc: "Metadata URL + copyable ACS",
    kind: "saml",
    brandPreset: "okta",
    iconHint: "okta",
  },
  {
    id: "custom-oidc",
    name: "Custom OIDC",
    tag: "Any IdP",
    desc: "Entra ID, Google, Authentik",
    kind: "oidc",
    brandPreset: "oidc",
    iconHint: "oidc",
  },
];

function kindLabel(kind: string): string {
  if (kind === "external_saml") return "SAML";
  if (kind === "external_github") return "GitHub";
  return "OIDC";
}

function primaryProviderLabel(item: AdminProviderConfigItem): string {
  const derived = deriveProviderLabel(item);
  if (derived !== item.provider_config_id) return derived;
  if (item.provider_kind === "external_github") return "GitHub";
  if (item.brand_preset === "okta") return "Okta";
  return derived;
}

function statusBadge(status: string): React.JSX.Element {
  if (status === "active") return <Badge tone="teal">active</Badge>;
  return <Badge tone="neutral">{dash(status)}</Badge>;
}

async function countMappingsByProvider(client: EshuApiClient): Promise<Map<string, number>> {
  const result = await loadIdPGroupMappings(client);
  const counts = new Map<string, number>();
  if (result.provenance !== "live") return counts;
  for (const m of result.mappings) {
    if (!m.provider_config_id) continue;
    counts.set(m.provider_config_id, (counts.get(m.provider_config_id) ?? 0) + 1);
  }
  return counts;
}

export function AdminProvidersPanel({
  client,
  baseUrl,
  onMutated,
}: {
  readonly client?: EshuApiClient;
  readonly baseUrl?: string;
  readonly onMutated?: () => void;
}): React.JSX.Element {
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [refreshKey, setRefreshKey] = useState(0);
  const [drawer, setDrawer] = useState<{
    readonly client: EshuApiClient | undefined;
    readonly mode: "create" | "edit";
    readonly item?: AdminProviderConfigItem;
    readonly initialKind?: ProviderConfigFormKind;
    readonly initialBrandPreset?: ProviderBrandPresetWrite;
  } | null>(null);
  const { confirm, confirmDialog } = useConfirm(client);

  const providersRes = useAsyncResource(
    async () => {
      const target = client!;
      const result = await loadProviderConfigs(target);
      return { client: target, result };
    },
    [client, refreshKey],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      fallbackError: "Providers unavailable from this source.",
    },
  );
  const mappingsRes = useAsyncResource(
    async () => {
      const target = client!;
      const counts = await countMappingsByProvider(target);
      return { client: target, counts };
    },
    [client, refreshKey],
    {
      enabled: Boolean(client),
      fallbackError: "Group mappings unavailable.",
    },
  );

  const matchedProviders =
    client && providersRes.data?.client === client ? providersRes.data.result : null;
  const mappingCounts =
    client && mappingsRes.data?.client === client
      ? mappingsRes.data.counts
      : new Map<string, number>();
  const activeDrawer = drawer && drawer.client === client ? drawer : null;
  const loaded = matchedProviders !== null;
  const loading = Boolean(client) && !loaded && !providersRes.error;
  const unavailable =
    !client || Boolean(providersRes.error) || matchedProviders?.provenance === "unavailable";
  const items = matchedProviders?.items ?? [];
  const truncated = matchedProviders?.truncated ?? false;

  const onTest = useCallback(
    async (item: AdminProviderConfigItem) => {
      if (!client) return;
      setBusyId(item.provider_config_id);
      setNotice(null);
      const result = await testProviderConfigConnection(client, item.provider_config_id);
      setBusyId(null);
      setNotice(
        result.ok
          ? `Test sign-in passed for ${item.provider_config_id}.${result.detail ? ` ${result.detail}` : ""}`
          : `Test sign-in failed for ${item.provider_config_id}.${result.detail ? ` ${result.detail}` : ""}`,
      );
    },
    [client],
  );

  const onEnable = useCallback(
    async (item: AdminProviderConfigItem) => {
      if (!client) return;
      if (!(await confirm(`Enable provider ${item.provider_config_id} on the login page?`))) {
        return;
      }
      setBusyId(item.provider_config_id);
      setNotice(null);
      const outcome = await enableProviderConfig(client, item.provider_config_id);
      setBusyId(null);
      if (outcome.ok) {
        setNotice(`Provider ${item.provider_config_id} enabled.`);
        setRefreshKey((k) => k + 1);
        onMutated?.();
      } else {
        setNotice(outcome.errorMessage ?? `Failed to enable ${item.provider_config_id}.`);
      }
    },
    [client, confirm, onMutated],
  );

  const onDisable = useCallback(
    async (item: AdminProviderConfigItem) => {
      if (!client) return;
      if (!(await confirm(`Disable provider ${item.provider_config_id}?`, { danger: true }))) {
        return;
      }
      setBusyId(item.provider_config_id);
      setNotice(null);
      const outcome = await disableProviderConfig(client, item.provider_config_id);
      setBusyId(null);
      if (outcome.ok) {
        setNotice(`Provider ${item.provider_config_id} disabled.`);
        setRefreshKey((k) => k + 1);
        onMutated?.();
      } else {
        setNotice(outcome.errorMessage ?? `Failed to disable ${item.provider_config_id}.`);
      }
    },
    [client, confirm, onMutated],
  );

  if (loading && !loaded) {
    return (
      <Panel title="Providers">
        <p className="empty-note">Loading providers…</p>
      </Panel>
    );
  }
  if (unavailable) {
    return (
      <Panel title="Providers">
        <p className="unavailable-note">Providers unavailable from this source.</p>
      </Panel>
    );
  }

  return (
    <Panel
      title="Providers"
      action={
        client ? (
          <button
            type="button"
            className="btn-ghost active"
            onClick={() => setDrawer({ client, mode: "create" })}
          >
            Add provider
          </button>
        ) : null
      }
    >
      {confirmDialog}
      {notice ? (
        <p className="empty-note admin-notice-bar" role="status">
          {notice}
        </p>
      ) : null}
      {truncated ? (
        <p className="empty-note">
          Showing first {items.length} (results truncated by the server).
        </p>
      ) : null}

      {items.length === 0 ? (
        <p className="empty-note">No identity providers configured.</p>
      ) : (
        <div className="table-scroll" role="region" aria-label="Providers table" tabIndex={0}>
          <table className="data-table admin-provider-table" aria-label="Providers">
            <thead>
              <tr>
                <th>Label</th>
                <th>Kind</th>
                <th>Status</th>
                <th>Last login</th>
                <th>Group mappings</th>
                <th>Secret rotation</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              {items.map((item) => {
                const envManaged = item.managed_by === "environment";
                const busy = busyId === item.provider_config_id;
                const count = mappingCounts.get(item.provider_config_id);
                const label = primaryProviderLabel(item);
                const orgs = item.configuration?.allowed_orgs ?? [];
                const exactRotation = fmt(item.updated_at);
                const relativeRotation = fmtRelative(item.updated_at);
                return (
                  <tr key={item.provider_config_id}>
                    <td>
                      <div className="provider-label-cell">
                        <span className="admin-brand-tile" aria-hidden="true">
                          <ProviderBrandIcon
                            iconHint={item.brand_preset ?? toFormKind(item.provider_kind)}
                            size={16}
                          />
                        </span>
                        <div className="admin-provider-identity">
                          <div className="admin-provider-name-row">
                            <span className="admin-provider-name">{label}</span>
                            {item.brand_preset ? (
                              <Badge tone="neutral">{item.brand_preset}</Badge>
                            ) : null}
                            {envManaged ? <Badge tone="violet">env-managed</Badge> : null}
                            {orgs.length > 0 ? (
                              <Badge tone="neutral">org: {orgs.join(", ")}</Badge>
                            ) : null}
                          </div>
                          {label !== item.provider_config_id ? (
                            <span
                              className="mono admin-provider-id"
                              title={item.provider_config_id}
                            >
                              {shortId(item.provider_config_id)}
                            </span>
                          ) : null}
                        </div>
                      </div>
                    </td>
                    <td>{kindLabel(item.provider_kind)}</td>
                    <td>{statusBadge(item.status)}</td>
                    <td>—</td>
                    <td>{count !== undefined ? count : "—"}</td>
                    <td title={exactRotation}>{relativeRotation}</td>
                    <td>
                      <div className="admin-row-actions">
                        <button
                          type="button"
                          className="btn-ghost"
                          disabled={busy || !client}
                          onClick={() => void onTest(item)}
                        >
                          {busy ? "Working…" : "Test"}
                        </button>
                        {item.status !== "active" && !envManaged ? (
                          <button
                            type="button"
                            className="btn-ghost active"
                            disabled={busy}
                            onClick={() => void onEnable(item)}
                          >
                            Enable
                          </button>
                        ) : null}
                        <button
                          type="button"
                          className="btn-ghost"
                          disabled={busy || envManaged}
                          title={
                            envManaged
                              ? "Defined by deployment — edit in your IaC, not here."
                              : undefined
                          }
                          onClick={() => setDrawer({ client, mode: "edit", item })}
                        >
                          Edit
                        </button>
                        {item.status === "active" ? (
                          <button
                            type="button"
                            className="btn-ghost"
                            disabled={busy || envManaged}
                            title={
                              envManaged
                                ? "Defined by deployment — edit in your IaC, not here."
                                : undefined
                            }
                            onClick={() => void onDisable(item)}
                          >
                            Disable
                          </button>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {client ? (
        <div className="admin-quick-catalog" aria-label="Quick-add identity provider templates">
          <div className="section-label">Quick-add provider templates</div>
          <div className="admin-catalog-grid">
            {QUICK_TEMPLATES.map((tpl) => (
              <button
                key={tpl.id}
                type="button"
                className="admin-catalog-card"
                onClick={() =>
                  setDrawer({
                    client,
                    mode: "create",
                    initialKind: tpl.kind,
                    initialBrandPreset: tpl.brandPreset,
                  })
                }
              >
                <div className="admin-catalog-top">
                  <span className="admin-catalog-brand">
                    <ProviderBrandIcon iconHint={tpl.iconHint} size={15} />
                    <strong>{tpl.name}</strong>
                  </span>
                  <Badge tone={tpl.tag === "Recommended" ? "teal" : "neutral"}>{tpl.tag}</Badge>
                </div>
                <span className="admin-catalog-desc">{tpl.desc}</span>
              </button>
            ))}
          </div>
        </div>
      ) : null}

      {activeDrawer && client ? (
        <Suspense fallback={null}>
          <ProviderConfigDrawer
            client={client}
            baseUrl={baseUrl ?? ""}
            existing={activeDrawer.mode === "edit" ? activeDrawer.item : undefined}
            initialKind={activeDrawer.initialKind}
            initialBrandPreset={activeDrawer.initialBrandPreset}
            onClose={() => setDrawer(null)}
            onSaved={() => {
              setRefreshKey((k) => k + 1);
              onMutated?.();
            }}
          />
        </Suspense>
      ) : null}
    </Panel>
  );
}
