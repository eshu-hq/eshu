// pages/ProfilePage.tsx
// Caller profile — identity provider, MFA state, active context + memberships,
// browser session list, and API token list. Data comes from three Slice-B
// endpoints. No secrets are rendered: session_hash, token_hash, csrf tokens,
// and MFA credential handles are never surfaced. An error on any section
// renders "—" / unavailable rather than fabricated data.
import { useState } from "react";

import { ProfilePasswordControl } from "./ProfilePasswordControl";
import { fmt, isExpired } from "./tokens/tokenFormat";
import { TokensSection } from "./tokens/TokensSection";
import { TOTPEnrollmentControl } from "./TOTPEnrollmentControl";
import type { EshuApiClient } from "../api/client";
import { loadProfile, loadSessions, loadTokens } from "../api/userProfile";
import type { ProfileData, BrowserSessionItem } from "../api/userProfile";
import { Panel, Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { StudioBentoStrip, StudioHeader, type StudioBentoTile } from "../components/studio";
import { useAsyncResource } from "../hooks/useAsyncResource";
import "./liveInventory.css";
import "./adminPage.css";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function providerLabel(id: string | undefined): string {
  return id && id.length > 0 ? id : "Local";
}

// ---------------------------------------------------------------------------
// Identity section
// ---------------------------------------------------------------------------

function IdentitySection({
  profile,
  unavailable,
  client,
  onEnrolled,
}: {
  readonly profile: ProfileData | null;
  readonly unavailable: boolean;
  readonly client?: EshuApiClient;
  readonly onEnrolled: () => void;
}): React.JSX.Element {
  if (unavailable) {
    return (
      <Panel title="Identity">
        <p className="unavailable-note">Profile unavailable from this source.</p>
      </Panel>
    );
  }
  const mfa = profile?.mfa;
  const isLocalAccount = Boolean(profile) && !profile?.external_provider_config_id;
  return (
    <Panel title="Identity">
      <dl className="kv-list">
        <dt>Identity provider</dt>
        <dd>{providerLabel(profile?.external_provider_config_id)}</dd>
        <dt>MFA active</dt>
        <dd>
          {mfa?.has_active_mfa ? (
            <Badge tone="teal">enabled</Badge>
          ) : (
            <Badge tone="neutral">none</Badge>
          )}
        </dd>
        {mfa?.has_active_mfa && mfa.factor_kind ? (
          <>
            <dt>Factor kind</dt>
            <dd>{mfa.factor_kind}</dd>
          </>
        ) : null}
      </dl>
      {client && isLocalAccount ? (
        <ProfilePasswordControl
          client={client}
          hasActiveMfa={Boolean(mfa?.has_active_mfa)}
          onChanged={onEnrolled}
        />
      ) : null}
      {client ? <TOTPEnrollmentControl client={client} onEnrolled={onEnrolled} /> : null}
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// Active context + memberships section
// ---------------------------------------------------------------------------

function ContextSection({
  profile,
  unavailable,
}: {
  readonly profile: ProfileData | null;
  readonly unavailable: boolean;
}): React.JSX.Element {
  if (unavailable) {
    return (
      <Panel title="Active context">
        <p className="unavailable-note">Profile unavailable from this source.</p>
      </Panel>
    );
  }
  const roleIds = profile?.role_ids ?? [];
  const memberships = profile?.memberships ?? [];
  return (
    <Panel title="Active context">
      <dl className="kv-list" aria-label="Active context details">
        <dt>Tenant</dt>
        <dd>{profile?.active_tenant_id ?? "—"}</dd>
        <dt>Workspace</dt>
        <dd>{profile?.active_workspace_id ?? "—"}</dd>
        <dt>Roles</dt>
        <dd>
          {roleIds.length > 0
            ? roleIds.map((r) => (
                <Badge key={r} tone="violet">
                  {r}
                </Badge>
              ))
            : "—"}
        </dd>
        <dt>Catalog enforced</dt>
        <dd>
          {profile?.permission_catalog_enforced ? (
            <Badge tone="teal">yes</Badge>
          ) : (
            <Badge tone="neutral">no</Badge>
          )}
        </dd>
      </dl>
      {memberships.length > 0 ? (
        <div className="table-scroll" role="region" aria-label="Memberships table" tabIndex={0}>
          <table className="data-table" aria-label="Memberships">
            <thead>
              <tr>
                <th>Tenant</th>
                <th>Workspace</th>
              </tr>
            </thead>
            <tbody>
              {memberships.map((m, i) => (
                <tr key={i}>
                  <td>{m.tenant_id}</td>
                  <td>{m.workspace_id}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// Effective permissions section (issue #4969): self-serve "why can't I see
// X" — each session's resolved roles and permission families, straight from
// GET /api/v0/auth/profile. This is the same signal capabilityAccess.ts (nav)
// and AdminPage's per-panel gating derive from server-side, so a user who is
// missing a nav item or Admin panel can check here what they'd need.
// ---------------------------------------------------------------------------

function PermissionsSection({
  profile,
  unavailable,
}: {
  readonly profile: ProfileData | null;
  readonly unavailable: boolean;
}): React.JSX.Element {
  if (unavailable) {
    return (
      <Panel title="Effective permissions">
        <p className="unavailable-note">Permissions unavailable from this source.</p>
      </Panel>
    );
  }
  const roleIds = profile?.role_ids ?? [];
  const families = profile?.allowed_permission_features ?? [];
  const enforced = profile?.permission_catalog_enforced ?? false;
  return (
    <Panel
      title="Effective permissions"
      sub="Your resolved roles and permission families — the same signal that gates navigation and the Admin area."
    >
      <dl className="kv-list" aria-label="Effective permissions details">
        <dt>Roles</dt>
        <dd>
          {roleIds.length > 0
            ? roleIds.map((r) => (
                <Badge key={r} tone="violet">
                  {r}
                </Badge>
              ))
            : "—"}
        </dd>
        <dt>Permission families</dt>
        <dd>
          {!enforced ? (
            <span className="unavailable-note">
              Catalog not enforced — every area is currently visible regardless of granted families.
            </span>
          ) : families.length > 0 ? (
            families.map((f) => (
              <Badge key={f} tone="teal">
                {f}
              </Badge>
            ))
          ) : (
            <span className="unavailable-note">No permission families granted.</span>
          )}
        </dd>
      </dl>
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// Sessions section
// ---------------------------------------------------------------------------

function SessionsSection({
  sessions,
  unavailable,
}: {
  readonly sessions: readonly BrowserSessionItem[];
  readonly unavailable: boolean;
}): React.JSX.Element {
  if (unavailable) {
    return (
      <Panel title="Browser sessions">
        <p className="unavailable-note">Sessions unavailable from this source.</p>
      </Panel>
    );
  }
  if (sessions.length === 0) {
    return (
      <Panel title="Browser sessions">
        <p className="empty-note">No sessions found.</p>
      </Panel>
    );
  }
  return (
    <Panel title="Browser sessions">
      <div className="table-scroll" role="region" aria-label="Browser sessions table" tabIndex={0}>
        <table className="data-table" aria-label="Browser sessions">
          <thead>
            <tr>
              <th>Issued</th>
              <th>Last seen</th>
              <th>Idle expires</th>
              <th>Absolute expires</th>
              <th>Workspace</th>
              <th>Status</th>
            </tr>
          </thead>
          <tbody>
            {sessions.map((s, i) => (
              <tr key={i} aria-current={s.current ? "true" : undefined}>
                <td>{fmt(s.issued_at)}</td>
                <td>{fmt(s.last_seen_at)}</td>
                <td>{fmt(s.idle_expires_at)}</td>
                <td>{fmt(s.absolute_expires_at)}</td>
                <td>{s.workspace_id ?? "—"}</td>
                <td>
                  {s.revoked_at ? (
                    <Badge tone="crit">revoked</Badge>
                  ) : s.current ? (
                    <Badge tone="teal">current</Badge>
                  ) : isExpired(s.idle_expires_at) || isExpired(s.absolute_expires_at) ? (
                    <Badge tone="neutral">expired</Badge>
                  ) : (
                    <Badge tone="neutral">active</Badge>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </Panel>
  );
}

// ---------------------------------------------------------------------------
// ProfilePage
// ---------------------------------------------------------------------------

export function ProfilePage({ client }: { readonly client?: EshuApiClient }): React.JSX.Element {
  const [profileRefresh, setProfileRefresh] = useState(0);
  const [tokensRefresh, setTokensRefresh] = useState(0);

  const profileRes = useAsyncResource(
    async () => ({ client, result: await loadProfile(client!) }),
    [client, profileRefresh],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      fallbackError: "Profile unavailable from this source.",
    },
  );
  const sessionsRes = useAsyncResource(
    async () => ({ client, result: await loadSessions(client!) }),
    [client, profileRefresh],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      fallbackError: "Sessions unavailable from this source.",
    },
  );
  const tokensRes = useAsyncResource(
    async () => ({ client, result: await loadTokens(client!) }),
    [client, tokensRefresh],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      fallbackError: "Tokens unavailable from this source.",
    },
  );

  const profileData =
    profileRes.data && profileRes.data.client === client ? profileRes.data.result : null;
  const sessionsData =
    sessionsRes.data && sessionsRes.data.client === client ? sessionsRes.data.result : null;
  const tokensData =
    tokensRes.data && tokensRes.data.client === client ? tokensRes.data.result : null;

  const loading =
    Boolean(client) &&
    ((profileData === null && !profileRes.error) ||
      (sessionsData === null && !sessionsRes.error) ||
      (tokensData === null && !tokensRes.error));

  const profile = client ? (profileData?.data ?? null) : null;
  const profileUnavailable =
    !client || Boolean(profileRes.error) || profileData?.provenance === "unavailable";
  const sessions = client ? (sessionsData?.sessions ?? []) : [];
  const sessionsUnavailable =
    !client || Boolean(sessionsRes.error) || sessionsData?.provenance === "unavailable";
  const tokens = client ? (tokensData?.tokens ?? []) : [];
  const tokensUnavailable =
    !client || Boolean(tokensRes.error) || tokensData?.provenance === "unavailable";

  // reloadProfile refreshes only the MFA-status-bearing profile panel after
  // a successful TOTP enrollment (issue #4986).
  function reloadProfile(): void {
    if (!client) return;
    setProfileRefresh((n) => n + 1);
  }

  // reloadTokens refreshes only the tokens panel after a create/rotate/revoke
  // (issue #5164).
  function reloadTokens(): void {
    if (!client) return;
    setTokensRefresh((n) => n + 1);
  }

  if (loading) {
    return <PageLoading title="Profile" message="Loading profile…" />;
  }

  const liveSessionCount = sessions.filter(
    (s) => !s.revoked_at && !isExpired(s.idle_expires_at) && !isExpired(s.absolute_expires_at),
  ).length;
  const usableTokenCount = tokens.filter((t) => !t.revoked_at && !isExpired(t.expires_at)).length;
  const roleCount = profile?.role_ids?.length ?? 0;
  const membershipCount = profile?.memberships?.length ?? 0;
  const hasMfa = Boolean(profile?.mfa?.has_active_mfa);

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "profile-auth",
      kicker: "Sign-in mode",
      value: profileUnavailable
        ? "—"
        : profile?.external_provider_config_id
          ? "SSO provider"
          : "Local account",
      sub: profileUnavailable
        ? "profile unavailable"
        : hasMfa
          ? "MFA enrolled"
          : "MFA not enrolled",
      tone: profileUnavailable ? "neutral" : hasMfa ? "teal" : "ember",
    },
    {
      id: "profile-roles",
      kicker: "Workspace roles",
      value: profileUnavailable ? "—" : String(roleCount),
      sub: profileUnavailable
        ? "profile unavailable"
        : `${membershipCount} ${membershipCount === 1 ? "membership" : "memberships"}`,
      tone: profileUnavailable || roleCount === 0 ? "neutral" : "violet",
    },
    {
      id: "profile-sessions",
      kicker: "Browser sessions",
      value: sessionsUnavailable ? "—" : String(sessions.length),
      sub: sessionsUnavailable ? "sessions unavailable" : `${liveSessionCount} live`,
      tone: sessionsUnavailable || liveSessionCount === 0 ? "neutral" : "teal",
    },
    {
      id: "profile-tokens",
      kicker: "Personal tokens",
      value: tokensUnavailable ? "—" : String(tokens.length),
      sub: tokensUnavailable ? "tokens unavailable" : `${usableTokenCount} usable`,
      tone: tokensUnavailable || usableTokenCount === 0 ? "neutral" : "teal",
    },
  ];

  const headerBadge = profileUnavailable ? (
    <Badge tone="neutral">Unavailable</Badge>
  ) : hasMfa ? (
    <Badge tone="teal">MFA on</Badge>
  ) : (
    <Badge tone="ember">MFA off</Badge>
  );

  return (
    <section className="page page-shell identity-shell">
      <StudioHeader
        eyebrow="ACCOUNT · PROFILE"
        title="Profile"
        badge={headerBadge}
        description="Caller identity, active tenant and workspace memberships, MFA enrollment, password rotation, browser sessions, and personal API tokens."
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Profile security posture" tiles={postureTiles} />
      </div>

      <div className="panel-grid">
        <IdentitySection
          profile={profile}
          unavailable={profileUnavailable}
          client={client}
          onEnrolled={reloadProfile}
        />
        <ContextSection profile={profile} unavailable={profileUnavailable} />
        <PermissionsSection profile={profile} unavailable={profileUnavailable} />
        <SessionsSection sessions={sessions} unavailable={sessionsUnavailable} />
        <TokensSection
          client={client}
          tokens={tokens}
          unavailable={tokensUnavailable}
          onChanged={reloadTokens}
        />
      </div>
    </section>
  );
}
