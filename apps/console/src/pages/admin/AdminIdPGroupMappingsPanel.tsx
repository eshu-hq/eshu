// pages/admin/AdminIdPGroupMappingsPanel.tsx
// IdP group->role mappings panel: lists mappings and offers a Create form plus
// a per-row Delete. Renders only opaque mapping_ref, provider config id, role
// id, status, and timestamps — NEVER the external group name.
import { useCallback, useState } from "react";

import { fmt, dash, truncatedNote, BUILTIN_ROLES } from "./adminFormat";
import {
  loadIdPGroupMappings,
  createIdPGroupMapping,
  deleteIdPGroupMapping,
} from "../../api/adminConsole";
import type { EshuApiClient } from "../../api/client";
import { Panel, Badge } from "../../components/atoms";
import { useConfirm } from "../../components/useConfirm";
import { useAsyncResource } from "../../hooks/useAsyncResource";

function statusBadge(status: string | undefined): React.JSX.Element {
  if (status === "active") return <Badge tone="teal">active</Badge>;
  if (status === "revoked" || status === "deleted") return <Badge tone="crit">{status}</Badge>;
  return <Badge tone="neutral">{dash(status)}</Badge>;
}

export function AdminIdPGroupMappingsPanel({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [provider, setProvider] = useState("");
  const [externalGroup, setExternalGroup] = useState("");
  const [role, setRole] = useState("");
  const [workspace, setWorkspace] = useState("");
  const [refreshKey, setRefreshKey] = useState(0);
  const { confirm, confirmDialog } = useConfirm(client);

  const res = useAsyncResource(() => loadIdPGroupMappings(client!), [client, refreshKey], {
    enabled: Boolean(client),
    initialLoading: Boolean(client),
    resetDataOnReload: true,
    fallbackError: "IdP group mappings unavailable from this source.",
  });

  const onCreate = useCallback(async () => {
    if (!client || provider.length === 0 || externalGroup.length === 0 || role.length === 0) {
      return;
    }
    if (!(await confirm(`Create mapping for provider ${provider} → role ${role}?`))) return;
    setBusy(true);
    setNotice(null);
    const ok = await createIdPGroupMapping(client, {
      provider_config_id: provider,
      external_group: externalGroup,
      role_id: role,
      workspace_id: workspace,
    });
    setBusy(false);
    if (ok) {
      setNotice(`Mapping created for ${provider} → ${role}.`);
      setProvider("");
      // Clear the raw external group input immediately; never retain it.
      setExternalGroup("");
      setRole("");
      setWorkspace("");
      setRefreshKey((k) => k + 1);
    } else {
      setNotice(`Failed to create mapping for ${provider} → ${role}.`);
    }
  }, [client, provider, externalGroup, role, workspace, confirm]);

  const onDelete = useCallback(
    async (mappingRef: string) => {
      if (!client) return;
      if (
        !(await confirm(`Delete mapping ${mappingRef}?`, { danger: true, confirmLabel: "Delete" }))
      ) {
        return;
      }
      setBusy(true);
      setNotice(null);
      const ok = await deleteIdPGroupMapping(client, mappingRef);
      setBusy(false);
      if (ok) {
        setNotice(`Mapping ${mappingRef} deleted.`);
        setRefreshKey((k) => k + 1);
      } else {
        setNotice(`Failed to delete mapping ${mappingRef}.`);
      }
    },
    [client, confirm],
  );

  const createForm = (
    <form
      className="admin-form"
      aria-label="Create group mapping"
      onSubmit={(e) => {
        e.preventDefault();
        void onCreate();
      }}
    >
      <input
        aria-label="Provider config ID"
        placeholder="Provider config ID"
        value={provider}
        onChange={(e) => setProvider(e.target.value)}
      />
      <input
        aria-label="External group"
        placeholder="External group"
        value={externalGroup}
        onChange={(e) => setExternalGroup(e.target.value)}
      />
      <input
        aria-label="Role ID"
        placeholder="Role ID"
        list="admin-mapping-role-options"
        value={role}
        onChange={(e) => setRole(e.target.value)}
      />
      <datalist id="admin-mapping-role-options">
        {BUILTIN_ROLES.map((r) => (
          <option key={r.id} value={r.id}>
            {r.summary}
          </option>
        ))}
      </datalist>
      <input
        aria-label="Workspace ID (optional)"
        placeholder="Workspace ID (optional)"
        value={workspace}
        onChange={(e) => setWorkspace(e.target.value)}
      />
      <button
        type="submit"
        className="btn-ghost"
        disabled={busy || provider.length === 0 || externalGroup.length === 0 || role.length === 0}
      >
        {busy ? "Working…" : "Create"}
      </button>
    </form>
  );

  const loading = Boolean(client) && res.loading && res.data === null;
  const unavailable = !client || Boolean(res.error) || res.data?.provenance === "unavailable";
  const items = res.data?.mappings ?? [];
  const truncated = res.data?.truncated ?? false;

  if (loading) {
    return (
      <Panel title="IdP group mappings">
        <p className="empty-note">Loading group mappings…</p>
      </Panel>
    );
  }
  if (unavailable) {
    return (
      <Panel title="IdP group mappings">
        {createForm}
        {confirmDialog}
        <p className="unavailable-note">IdP group mappings unavailable from this source.</p>
      </Panel>
    );
  }

  return (
    <Panel title="IdP group mappings">
      {createForm}
      {confirmDialog}
      {notice ? (
        <p className="empty-note" role="status">
          {notice}
        </p>
      ) : null}
      {truncated ? <p className="empty-note">{truncatedNote(truncated, items.length)}</p> : null}
      {items.length === 0 ? (
        <p className="empty-note">No group mappings found.</p>
      ) : (
        <div
          className="table-scroll"
          role="region"
          aria-label="IdP group mappings table"
          tabIndex={0}
        >
          <table className="data-table" aria-label="IdP group mappings">
            <thead>
              <tr>
                <th>Mapping ref</th>
                <th>Provider</th>
                <th>Role</th>
                <th>Status</th>
                <th>Effective</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {items.map((m) => (
                <tr key={m.mapping_ref}>
                  <td className="mono">{m.mapping_ref}</td>
                  <td className="mono">{dash(m.provider_config_id)}</td>
                  <td>{dash(m.role_id)}</td>
                  <td>{statusBadge(m.status)}</td>
                  <td>{fmt(m.effective_at)}</td>
                  <td>
                    <button
                      type="button"
                      className="btn-ghost"
                      disabled={busy}
                      onClick={() => void onDelete(m.mapping_ref)}
                    >
                      Delete
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}
