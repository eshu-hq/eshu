// pages/admin/AdminTokensPanel.tsx
// API tokens panel: lists every user's generated API tokens within the tenant,
// offers a per-row Revoke, and a create form for a service_principal token.
import { useCallback, useState } from "react";

import { fmt, dash, truncatedNote } from "./adminFormat";
import { CreateServicePrincipalTokenControl } from "./CreateServicePrincipalTokenControl";
import { loadApiTokens, revokeApiToken } from "../../api/adminConsole";
import type { EshuApiClient } from "../../api/client";
import { Panel, Badge } from "../../components/atoms";
import { useConfirm } from "../../components/useConfirm";
import { useAsyncResource } from "../../hooks/useAsyncResource";

function statusBadge(status: string | undefined, revokedAt: string | undefined): React.JSX.Element {
  if (revokedAt || status === "revoked") return <Badge tone="crit">revoked</Badge>;
  if (status === "active") return <Badge tone="teal">active</Badge>;
  return <Badge tone="neutral">{dash(status)}</Badge>;
}

export function AdminTokensPanel({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [refreshKey, setRefreshKey] = useState(0);
  const { confirm, confirmDialog } = useConfirm(client);

  const res = useAsyncResource(() => loadApiTokens(client!), [client, refreshKey], {
    enabled: Boolean(client),
    initialLoading: Boolean(client),
    resetDataOnReload: true,
    fallbackError: "API tokens unavailable from this source.",
  });

  const onRevoke = useCallback(
    async (tokenId: string) => {
      if (!client) return;
      if (!(await confirm(`Revoke API token ${tokenId}?`, { danger: true }))) return;
      setBusyId(tokenId);
      setNotice(null);
      const ok = await revokeApiToken(client, tokenId);
      setBusyId(null);
      if (ok) {
        setNotice(`Token ${tokenId} revoked.`);
        setRefreshKey((k) => k + 1);
      } else {
        setNotice(`Failed to revoke token ${tokenId}.`);
      }
    },
    [client, confirm],
  );

  const loading = Boolean(client) && res.loading && res.data === null;
  const unavailable = !client || Boolean(res.error) || res.data?.provenance === "unavailable";
  const items = res.data?.tokens ?? [];
  const truncated = res.data?.truncated ?? false;

  if (loading) {
    return (
      <Panel title="API tokens">
        <p className="empty-note">Loading tokens…</p>
      </Panel>
    );
  }
  if (unavailable) {
    return (
      <Panel title="API tokens">
        <p className="unavailable-note">API tokens unavailable from this source.</p>
      </Panel>
    );
  }

  return (
    <Panel title="API tokens">
      {confirmDialog}
      {notice ? (
        <p className="empty-note" role="status">
          {notice}
        </p>
      ) : null}
      {truncated ? <p className="empty-note">{truncatedNote(truncated, items.length)}</p> : null}
      {items.length === 0 ? (
        <p className="empty-note">No API tokens found.</p>
      ) : (
        <div
          className="table-scroll"
          role="region"
          aria-label="Admin API tokens table"
          tabIndex={0}
        >
          <table className="data-table" aria-label="API tokens">
            <thead>
              <tr>
                <th>Token ID</th>
                <th>Label</th>
                <th>Class</th>
                <th>Owner</th>
                <th>Status</th>
                <th>Issued</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {items.map((t) => {
                const revoked = Boolean(t.revoked_at) || t.status === "revoked";
                return (
                  <tr key={t.token_id}>
                    <td className="mono">{t.token_id}</td>
                    <td>{dash(t.display_label)}</td>
                    <td>{dash(t.token_class)}</td>
                    <td className="mono">{dash(t.user_id ?? t.service_principal_id)}</td>
                    <td>{statusBadge(t.status, t.revoked_at)}</td>
                    <td>{fmt(t.issued_at)}</td>
                    <td>
                      <button
                        type="button"
                        className="btn-ghost"
                        disabled={busyId === t.token_id || revoked}
                        onClick={() => void onRevoke(t.token_id)}
                      >
                        {busyId === t.token_id ? "Revoking…" : "Revoke"}
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {client ? (
        <CreateServicePrincipalTokenControl
          client={client}
          onCreated={() => setRefreshKey((k) => k + 1)}
        />
      ) : null}
    </Panel>
  );
}
