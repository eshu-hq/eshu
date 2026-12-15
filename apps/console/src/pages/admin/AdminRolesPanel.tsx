// pages/admin/AdminRolesPanel.tsx
// Roles & grants panel (read-only). Lists the tenant's roles and collapses
// large grant lists behind an expandable toggle so the Roles table remains
// scannable even when built-in roles carry dozens of capability grants.
import { useMemo, useState } from "react";

import { dash, truncatedNote } from "./adminFormat";
import { loadRoles } from "../../api/adminConsole";
import type { EshuApiClient } from "../../api/client";
import { Panel, Badge } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

const INLINE_GRANT_LIMIT = 3;

export function AdminRolesPanel({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [query, setQuery] = useState("");
  const [expandedRoles, setExpandedRoles] = useState<ReadonlySet<string>>(() => new Set());

  const res = useAsyncResource(() => loadRoles(client!), [client], {
    enabled: Boolean(client),
    initialLoading: Boolean(client),
    resetDataOnReload: true,
    fallbackError: "Roles unavailable from this source.",
  });

  const loading = Boolean(client) && res.loading && res.data === null;
  const unavailable = !client || Boolean(res.error) || res.data?.provenance === "unavailable";
  const roles = useMemo(() => res.data?.roles ?? [], [res.data]);
  const truncated = res.data?.truncated ?? false;

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (needle === "") return roles;
    return roles.filter((role) => {
      const grants = (role.grants ?? [])
        .map(
          (g) =>
            `${g.action ?? ""} ${g.feature ?? ""} ${g.data_class ?? ""} ${g.scope_class ?? ""}`,
        )
        .join(" ");
      return `${role.role_id} ${role.status ?? ""} ${grants}`.toLowerCase().includes(needle);
    });
  }, [query, roles]);

  function toggleRole(roleId: string): void {
    setExpandedRoles((current) => {
      const next = new Set(current);
      if (next.has(roleId)) next.delete(roleId);
      else next.add(roleId);
      return next;
    });
  }

  if (loading) {
    return (
      <Panel title="Roles & grants">
        <p className="empty-note">Loading roles…</p>
      </Panel>
    );
  }
  if (unavailable) {
    return (
      <Panel title="Roles & grants">
        <p className="unavailable-note">Roles unavailable from this source.</p>
      </Panel>
    );
  }

  return (
    <Panel
      title="Roles & grants"
      sub={`${filtered.length} of ${roles.length} roles`}
      action={
        roles.length > 0 ? (
          <div className="searchbox compact">
            <input
              aria-label="Filter roles and grants"
              placeholder="Filter role or grant…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
        ) : null
      }
    >
      {truncated ? <p className="empty-note">{truncatedNote(truncated, roles.length)}</p> : null}
      {roles.length === 0 ? (
        <p className="empty-note">No roles found.</p>
      ) : (
        <div
          className="table-scroll"
          role="region"
          aria-label="Roles and grants table"
          tabIndex={0}
        >
          <table className="data-table" aria-label="Roles and grants">
            <thead>
              <tr>
                <th>Role</th>
                <th>Status</th>
                <th>Built-in</th>
                <th>Grants (action / feature / data / scope)</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((role) => {
                const grants = role.grants ?? [];
                const filterActive = query.trim() !== "";
                const collapsible = grants.length > INLINE_GRANT_LIMIT && !filterActive;
                const expanded = expandedRoles.has(role.role_id);
                const visibleGrants = collapsible && !expanded ? [] : grants;
                return (
                  <tr key={role.role_id}>
                    <td className="mono">{role.role_id}</td>
                    <td>{dash(role.status)}</td>
                    <td>
                      {role.built_in ? (
                        <Badge tone="violet">built-in</Badge>
                      ) : (
                        <Badge tone="neutral">custom</Badge>
                      )}
                    </td>
                    <td>
                      {grants.length === 0 ? (
                        "—"
                      ) : collapsible ? (
                        <div>
                          <button
                            type="button"
                            className="btn-ghost"
                            aria-expanded={expanded}
                            onClick={() => toggleRole(role.role_id)}
                          >
                            {expanded
                              ? `Hide ${grants.length} grants`
                              : `Show ${grants.length} grants`}
                          </button>
                          {expanded ? (
                            <div className="admin-grants-list">
                              {visibleGrants.map((g, i) => (
                                <div key={g.grant_id ?? i} className="grant-line mono">
                                  {dash(g.action)} / {dash(g.feature)} / {dash(g.data_class)} /{" "}
                                  {dash(g.scope_class)}
                                </div>
                              ))}
                            </div>
                          ) : null}
                        </div>
                      ) : (
                        <div className="admin-grants-list">
                          {grants.map((g, i) => (
                            <div key={g.grant_id ?? i} className="grant-line mono">
                              {dash(g.action)} / {dash(g.feature)} / {dash(g.data_class)} /{" "}
                              {dash(g.scope_class)}
                            </div>
                          ))}
                        </div>
                      )}
                    </td>
                  </tr>
                );
              })}
              {filtered.length === 0 ? (
                <tr>
                  <td colSpan={4} className="empty">
                    No roles match this filter.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}
