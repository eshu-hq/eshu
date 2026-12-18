// pages/admin/AdminAssignmentsPanel.tsx
// Role-assignment panel: lists membership-role assignments and offers a Grant
// form plus a per-row Revoke. Renders ids, source, status, and timestamps only.
import { useCallback, useState } from "react";

import { fmt, dash, truncatedNote, BUILTIN_ROLES } from "./adminFormat";
import { AdminPasswordResetForm } from "./AdminPasswordResetForm";
import {
  loadRoleAssignments,
  grantRoleAssignment,
  revokeRoleAssignment,
  resetLocalUserPassword,
} from "../../api/adminConsole";
import type { RoleAssignmentItem } from "../../api/adminConsole";
import type { EshuApiClient } from "../../api/client";
import { Panel, Badge } from "../../components/atoms";
import { useConfirm } from "../../components/useConfirm";
import { useAsyncResource } from "../../hooks/useAsyncResource";

function statusBadge(status: string | undefined): React.JSX.Element {
  if (status === "revoked") return <Badge tone="crit">revoked</Badge>;
  if (status === "active") return <Badge tone="teal">active</Badge>;
  return <Badge tone="neutral">{dash(status)}</Badge>;
}

interface DescribedUser {
  readonly title: string | null;
  readonly displayName: string;
  readonly isBootstrapOwner: boolean;
}

function describeAssignmentUser(item: RoleAssignmentItem): DescribedUser {
  if (item.assignment_source === "bootstrap") {
    const isBootstrapOwner = item.role_id === "owner" || item.role_id === "admin";
    const title = isBootstrapOwner ? "Bootstrap admin" : "Bootstrap user";
    return {
      title,
      displayName: `${title} (${item.user_id})`,
      isBootstrapOwner,
    };
  }
  return {
    title: null,
    displayName: item.user_id,
    isBootstrapOwner: false,
  };
}

export function AdminAssignmentsPanel({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [grantUser, setGrantUser] = useState("");
  const [grantRole, setGrantRole] = useState("");
  const [grantWorkspace, setGrantWorkspace] = useState("");
  const [refreshKey, setRefreshKey] = useState(0);
  const [resetSelection, setResetSelection] = useState<{
    readonly client: EshuApiClient;
    readonly item: RoleAssignmentItem;
  } | null>(null);
  const { confirm, confirmDialog } = useConfirm(client);

  const res = useAsyncResource(() => loadRoleAssignments(client!), [client, refreshKey], {
    enabled: Boolean(client),
    initialLoading: Boolean(client),
    resetDataOnReload: true,
    fallbackError: "Role assignments unavailable from this source.",
  });

  const onGrant = useCallback(async () => {
    if (!client || grantUser.length === 0 || grantRole.length === 0) return;
    if (!(await confirm(`Grant role ${grantRole} to user ${grantUser}?`))) return;
    setBusy(true);
    setNotice(null);
    const ok = await grantRoleAssignment(client, {
      user_id: grantUser,
      role_id: grantRole,
      workspace_id: grantWorkspace,
    });
    setBusy(false);
    if (ok) {
      setNotice(`Granted ${grantRole} to ${grantUser}.`);
      setGrantUser("");
      setGrantRole("");
      setGrantWorkspace("");
      setRefreshKey((k) => k + 1);
    } else {
      setNotice(`Failed to grant ${grantRole} to ${grantUser}.`);
    }
  }, [client, grantUser, grantRole, grantWorkspace, confirm]);

  const onRevoke = useCallback(
    async (item: RoleAssignmentItem) => {
      if (!client) return;
      const desc = describeAssignmentUser(item);
      const prompt = desc.isBootstrapOwner
        ? `Revoke bootstrap owner role from ${desc.displayName}? Make sure another active owner exists before revoking.`
        : `Revoke role ${item.role_id} from user ${item.user_id}?`;
      if (!(await confirm(prompt, { danger: true }))) {
        return;
      }
      setBusy(true);
      setNotice(null);
      const ok = await revokeRoleAssignment(client, {
        user_id: item.user_id,
        role_id: item.role_id,
        workspace_id: item.workspace_id,
      });
      setBusy(false);
      if (ok) {
        setNotice(`Revoked ${item.role_id} from ${desc.displayName}.`);
        setRefreshKey((k) => k + 1);
      } else {
        setNotice(`Failed to revoke ${item.role_id} from ${desc.displayName}.`);
      }
    },
    [client, confirm],
  );

  const activeResetItem =
    resetSelection && client && resetSelection.client === client ? resetSelection.item : null;

  const onResetPasswordSubmit = useCallback(
    async (password: string): Promise<string | null> => {
      if (!client || !activeResetItem) return "No user selected.";
      const desc = describeAssignmentUser(activeResetItem);
      const confirmed = await confirm(
        `Reset password for ${desc.displayName}? Their current password will stop working immediately.`,
        { danger: true },
      );
      if (!confirmed) return null;
      setBusy(true);
      setNotice(null);
      const result = await resetLocalUserPassword(client, activeResetItem.user_id, password);
      setBusy(false);
      if (result.status === "ok") {
        setResetSelection(null);
        setNotice(`Password updated for ${desc.displayName}. Existing credentials were revoked.`);
        return null;
      }
      if (result.status === "forbidden") {
        return "Password reset requires owner or identity admin permissions.";
      }
      if (result.status === "invalid") {
        return result.message ?? "Password was rejected by the server.";
      }
      return result.message;
    },
    [client, activeResetItem, confirm],
  );

  const grantForm = (
    <form
      className="admin-form"
      aria-label="Grant role assignment"
      onSubmit={(e) => {
        e.preventDefault();
        void onGrant();
      }}
    >
      <input
        aria-label="User ID"
        placeholder="User ID"
        value={grantUser}
        onChange={(e) => setGrantUser(e.target.value)}
      />
      <input
        aria-label="Role ID"
        placeholder="Role ID"
        list="admin-assignment-role-options"
        value={grantRole}
        onChange={(e) => setGrantRole(e.target.value)}
      />
      <datalist id="admin-assignment-role-options">
        {BUILTIN_ROLES.map((r) => (
          <option key={r.id} value={r.id}>
            {r.summary}
          </option>
        ))}
      </datalist>
      <input
        aria-label="Workspace ID (optional)"
        placeholder="Workspace ID (optional)"
        value={grantWorkspace}
        onChange={(e) => setGrantWorkspace(e.target.value)}
      />
      <button
        type="submit"
        className="btn-ghost"
        disabled={busy || grantUser.length === 0 || grantRole.length === 0}
      >
        {busy ? "Working…" : "Grant"}
      </button>
    </form>
  );

  const loading = Boolean(client) && res.loading && res.data === null;
  const unavailable = !client || Boolean(res.error) || res.data?.provenance === "unavailable";
  const items = res.data?.assignments ?? [];
  const truncated = res.data?.truncated ?? false;

  if (loading) {
    return (
      <Panel title="Role assignments">
        <p className="empty-note">Loading role assignments…</p>
      </Panel>
    );
  }
  if (unavailable) {
    return (
      <Panel title="Role assignments">
        {grantForm}
        {confirmDialog}
        <p className="unavailable-note">Role assignments unavailable from this source.</p>
      </Panel>
    );
  }

  return (
    <Panel title="Role assignments">
      {grantForm}
      {confirmDialog}
      {activeResetItem ? (
        <AdminPasswordResetForm
          key={activeResetItem.user_id}
          targetLabel={describeAssignmentUser(activeResetItem).displayName}
          busy={busy}
          onCancel={() => setResetSelection(null)}
          onSubmit={onResetPasswordSubmit}
        />
      ) : null}
      {notice ? (
        <p className="empty-note" role="status">
          {notice}
        </p>
      ) : null}
      {truncated ? <p className="empty-note">{truncatedNote(truncated, items.length)}</p> : null}
      {items.length === 0 ? (
        <p className="empty-note">No role assignments found.</p>
      ) : (
        <div
          className="table-scroll"
          role="region"
          aria-label="Role assignments table"
          tabIndex={0}
        >
          <table className="data-table" aria-label="Role assignments">
            <thead>
              <tr>
                <th>User</th>
                <th>Role</th>
                <th>Source</th>
                <th>Status</th>
                <th>Effective</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {items.map((a, i) => {
                const desc = describeAssignmentUser(a);
                return (
                  <tr key={`${a.user_id}:${a.role_id}:${i}`}>
                    {desc.title ? (
                      <td>
                        <div className="admin-user-cell">
                          <span className="admin-user-label">{desc.title}</span>
                          <span className="mono admin-user-subid">{a.user_id}</span>
                        </div>
                      </td>
                    ) : (
                      <td className="mono">{a.user_id}</td>
                    )}
                    <td>{a.role_id}</td>
                    <td>{dash(a.assignment_source)}</td>
                    <td>{statusBadge(a.status)}</td>
                    <td>{fmt(a.effective_at)}</td>
                    <td>
                      <div className="admin-row-actions">
                        <button
                          type="button"
                          className="btn-ghost"
                          disabled={busy || a.status === "revoked"}
                          onClick={() => {
                            if (!client) return;
                            setNotice(null);
                            setResetSelection({ client, item: a });
                          }}
                        >
                          Reset password
                        </button>
                        <button
                          type="button"
                          className="btn-ghost"
                          disabled={busy || a.status === "revoked"}
                          onClick={() => void onRevoke(a)}
                        >
                          Revoke
                        </button>
                      </div>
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
