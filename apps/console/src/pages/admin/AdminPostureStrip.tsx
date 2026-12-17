// pages/admin/AdminPostureStrip.tsx
// 4-tile Bento security posture strip rendered at the top of Admin ->
// Identity & Access. Reads provider-configs and sign-in-policy summaries via
// useAsyncResource (zero useEffect, never fetches Audit/Tokens eagerly) and
// degrades cleanly to em-dashes when unavailable.
import { loadProviderConfigs } from "../../api/adminProviderConfig";
import { loadAdminSignInPolicy } from "../../api/adminSignInPolicy";
import type { EshuApiClient } from "../../api/client";
import { useAsyncResource } from "../../hooks/useAsyncResource";

function formatSessionWindow(
  idleSec?: number,
  absSec?: number,
): {
  readonly value: string;
  readonly detail: string;
} {
  const idleMin = idleSec && idleSec > 0 ? Math.round(idleSec / 60) : 30;
  const absMin = absSec && absSec > 0 ? Math.round(absSec / 60) : 720;
  const isDefault = (!idleSec || idleSec <= 0) && (!absSec || absSec <= 0);
  const absLabel = absMin >= 60 && absMin % 60 === 0 ? `${absMin / 60}h` : `${absMin}m`;
  return {
    value: `${idleMin}m / ${absLabel}`,
    detail: isDefault ? "process defaults (idle / max)" : "custom idle / max lifetime",
  };
}

export function AdminPostureStrip({
  client,
  refreshKey = 0,
}: {
  readonly client?: EshuApiClient;
  readonly refreshKey?: number;
}): React.JSX.Element {
  const res = useAsyncResource(
    async () => {
      const target = client!;
      const [providers, policy] = await Promise.all([
        loadProviderConfigs(target),
        loadAdminSignInPolicy(target),
      ]);
      return { client: target, providers, policy };
    },
    [client, refreshKey],
    {
      enabled: Boolean(client),
      fallbackError: "Posture unavailable.",
    },
  );

  const matched = res.data && res.data.client === client ? res.data : null;
  const providersLive = matched?.providers.provenance === "live";
  const policyLive = matched?.policy.provenance === "live" && Boolean(matched.policy.policy);
  const items = providersLive ? matched.providers.items : [];
  const activeCount = items.filter((p) => p.status === "active").length;
  const draftCount = items.filter((p) => p.status !== "active").length;
  const policy = policyLive ? matched.policy.policy : undefined;

  const signInMode = !policy
    ? "—"
    : policy.require_sso
      ? "SSO only"
      : activeCount > 0
        ? "Hybrid"
        : "Local only";
  const signInSub = !policy
    ? "sign-in policy unavailable"
    : policy.require_sso
      ? "local hidden · break-glass on"
      : activeCount > 0
        ? "local + SSO · break-glass on"
        : "add an IdP to enable SSO";

  const providersVal = !providersLive
    ? "—"
    : activeCount > 0
      ? `${activeCount} active`
      : draftCount > 0
        ? `${draftCount} draft`
        : "None";
  const providersSub = !providersLive
    ? "providers unavailable"
    : draftCount > 0
      ? `${draftCount} draft ready to test or enable`
      : activeCount > 0
        ? "all configured providers live"
        : "GitHub, Okta OIDC, or SAML";

  const mfaVal = !policy ? "—" : policy.require_mfa_for_all_users ? "All users" : "Admins only";
  const mfaSub = !policy
    ? "policy unavailable"
    : policy.allow_local_user_creation
      ? "local invites enabled"
      : "SSO-linked invites only";

  const session = policy
    ? formatSessionWindow(policy.idle_timeout_seconds, policy.absolute_timeout_seconds)
    : { value: "—", detail: "session window unavailable" };

  const modeTone = !policy ? "off" : policy.require_sso || activeCount > 0 ? "ok" : "warn";

  return (
    <div className="admin-bento-strip" aria-label="Identity and access security posture">
      <div className="admin-bento-tile">
        <span className="admin-bento-k">Sign-in mode</span>
        <strong className="admin-bento-v">
          <span className={`admin-status-dot ${modeTone}`} aria-hidden="true" />
          {signInMode}
        </strong>
        <span className="admin-bento-sub">{signInSub}</span>
      </div>

      <div className="admin-bento-tile">
        <span className="admin-bento-k">Identity providers</span>
        <strong className="admin-bento-v">{providersVal}</strong>
        <span className="admin-bento-sub">{providersSub}</span>
      </div>

      <div className="admin-bento-tile">
        <span className="admin-bento-k">MFA enforcement</span>
        <strong className="admin-bento-v">{mfaVal}</strong>
        <span className="admin-bento-sub">{mfaSub}</span>
      </div>

      <div className="admin-bento-tile">
        <span className="admin-bento-k">Session window</span>
        <strong className="admin-bento-v">{session.value}</strong>
        <span className="admin-bento-sub">{session.detail}</span>
      </div>
    </div>
  );
}
