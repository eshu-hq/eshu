// pages/admin/AdminInvitationsPanel.tsx
// Invitations panel: lists the tenant's invitations and offers a Revoke action.
// Renders only ids, role ids, status, and timestamps — never the invite code,
// invitee handle, or inviter identity (all hash-only server-side).
import { useCallback, useState } from "react";

import { fmt, dash, truncatedNote } from "./adminFormat";
import { loadInvitations, revokeInvitation } from "../../api/adminConsole";
import type { EshuApiClient } from "../../api/client";
import { Panel, Badge } from "../../components/atoms";
import { useConfirm } from "../../components/useConfirm";
import { useAsyncResource } from "../../hooks/useAsyncResource";

function statusBadge(status: string | undefined): React.JSX.Element {
  if (status === "revoked") return <Badge tone="crit">revoked</Badge>;
  if (status === "accepted") return <Badge tone="teal">accepted</Badge>;
  if (status === "expired") return <Badge tone="neutral">expired</Badge>;
  return <Badge tone="violet">{dash(status)}</Badge>;
}

export function AdminInvitationsPanel({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [refreshKey, setRefreshKey] = useState(0);
  const { confirm, confirmDialog } = useConfirm(client);

  const res = useAsyncResource(() => loadInvitations(client!), [client, refreshKey], {
    enabled: Boolean(client),
    initialLoading: Boolean(client),
    resetDataOnReload: true,
    fallbackError: "Invitations unavailable from this source.",
  });

  const onRevoke = useCallback(
    async (inviteId: string) => {
      if (!client) return;
      if (!(await confirm(`Revoke invitation ${inviteId}?`, { danger: true }))) return;
      setBusyId(inviteId);
      setNotice(null);
      const ok = await revokeInvitation(client, inviteId);
      setBusyId(null);
      if (ok) {
        setNotice(`Invitation ${inviteId} revoked.`);
        setRefreshKey((k) => k + 1);
      } else {
        setNotice(`Failed to revoke invitation ${inviteId}.`);
      }
    },
    [client, confirm],
  );

  const loading = Boolean(client) && res.loading && res.data === null;
  const unavailable = !client || Boolean(res.error) || res.data?.provenance === "unavailable";
  const items = res.data?.invitations ?? [];
  const truncated = res.data?.truncated ?? false;

  if (loading) {
    return (
      <Panel title="Invitations">
        <p className="empty-note">Loading invitations…</p>
      </Panel>
    );
  }
  if (unavailable) {
    return (
      <Panel title="Invitations">
        <p className="unavailable-note">Invitations unavailable from this source.</p>
      </Panel>
    );
  }

  return (
    <Panel title="Invitations">
      {confirmDialog}
      {notice ? (
        <p className="empty-note" role="status">
          {notice}
        </p>
      ) : null}
      {truncated ? <p className="empty-note">{truncatedNote(truncated, items.length)}</p> : null}
      {items.length === 0 ? (
        <p className="empty-note">No invitations found.</p>
      ) : (
        <div className="table-scroll" role="region" aria-label="Invitations table" tabIndex={0}>
          <table className="data-table" aria-label="Invitations">
            <thead>
              <tr>
                <th>Invite ID</th>
                <th>Role</th>
                <th>Status</th>
                <th>Expires</th>
                <th>Created</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {items.map((inv) => {
                const terminal =
                  inv.status === "revoked" || inv.status === "accepted" || inv.status === "expired";
                return (
                  <tr key={inv.invite_id}>
                    <td className="mono">{inv.invite_id}</td>
                    <td>{dash(inv.role_id)}</td>
                    <td>{statusBadge(inv.status)}</td>
                    <td>{fmt(inv.expires_at)}</td>
                    <td>{fmt(inv.created_at)}</td>
                    <td>
                      <button
                        type="button"
                        className="btn-ghost"
                        disabled={busyId === inv.invite_id || terminal}
                        onClick={() => void onRevoke(inv.invite_id)}
                      >
                        {busyId === inv.invite_id ? "Revoking…" : "Revoke"}
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}
