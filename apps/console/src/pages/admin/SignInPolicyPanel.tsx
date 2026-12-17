// pages/admin/SignInPolicyPanel.tsx
// Sign-in policy panel (#4968, epic #4962): reads and writes the tenant
// sign-in policy (require SSO, allow local user creation, require MFA for all
// users, session lifetimes) with sleek switch controls paired beside a live
// Sign-In page preview. The server remains the sole authorization and
// require_sso guardrail boundary.
import { useCallback, useRef, useState } from "react";

import { fmt } from "./adminFormat";
import { ProviderLoginPreview } from "./ProviderLoginPreview";
import "./adminIdentityStudio.css";
import { loadAdminSignInPolicy, updateAdminSignInPolicy } from "../../api/adminSignInPolicy";
import type { AdminSignInPolicy, SignInPolicyUpdateInput } from "../../api/adminSignInPolicy";
import type { EshuApiClient } from "../../api/client";
import { Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

function secondsToMinutesInput(seconds: number | undefined): string {
  if (!seconds) return "";
  return String(Math.round(seconds / 60));
}

function minutesInputToSeconds(value: string): number | undefined {
  const trimmed = value.trim();
  if (trimmed === "") return undefined;
  const minutes = Number(trimmed);
  if (!Number.isFinite(minutes) || minutes <= 0) return undefined;
  return Math.round(minutes * 60);
}

export function SignInPolicyPanel({
  client,
  onPolicyChanged,
}: {
  readonly client?: EshuApiClient;
  readonly onPolicyChanged?: () => void;
}): React.JSX.Element {
  const [policyOverride, setPolicyOverride] = useState<{
    readonly client: EshuApiClient | undefined;
    readonly policy: AdminSignInPolicy;
  } | null>(null);
  const [savingClient, setSavingClient] = useState<EshuApiClient | null>(null);
  const [noticeState, setNoticeState] = useState<{
    readonly client: EshuApiClient | undefined;
    readonly text: string;
    readonly isError: boolean;
  } | null>(null);
  const [idleMinutesInput, setIdleMinutesInput] = useState("");
  const [absoluteMinutesInput, setAbsoluteMinutesInput] = useState("");

  const activeClientRef = useRef(client);
  activeClientRef.current = client;

  const res = useAsyncResource(
    async () => ({ client, result: await loadAdminSignInPolicy(client!) }),
    [client],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      fallbackError: "Sign-in policy unavailable from this source.",
      onSuccess: ({ result: loaded }) => {
        setPolicyOverride(null);
        setIdleMinutesInput(secondsToMinutesInput(loaded.policy?.idle_timeout_seconds));
        setAbsoluteMinutesInput(secondsToMinutesInput(loaded.policy?.absolute_timeout_seconds));
      },
    },
  );

  const applyUpdate = useCallback(
    async (input: SignInPolicyUpdateInput) => {
      if (!client) return;
      const targetClient = client;
      setSavingClient(targetClient);
      setNoticeState(null);
      const outcome = await updateAdminSignInPolicy(targetClient, input);
      if (activeClientRef.current !== targetClient) return;
      setSavingClient(null);
      if (outcome.ok && outcome.policy) {
        setPolicyOverride({ client: targetClient, policy: outcome.policy });
        setIdleMinutesInput(secondsToMinutesInput(outcome.policy.idle_timeout_seconds));
        setAbsoluteMinutesInput(secondsToMinutesInput(outcome.policy.absolute_timeout_seconds));
        setNoticeState({ client: targetClient, text: "Sign-in policy updated.", isError: false });
        onPolicyChanged?.();
      } else {
        setNoticeState({
          client: targetClient,
          text: outcome.errorMessage ?? "Failed to update sign-in policy.",
          isError: true,
        });
      }
    },
    [client, onPolicyChanged],
  );

  const saving = Boolean(client) && savingClient === client;
  const notice = noticeState && noticeState.client === client ? noticeState.text : null;
  const noticeIsError = Boolean(
    noticeState && noticeState.client === client && noticeState.isError,
  );

  const loadedData = res.data && res.data.client === client ? res.data.result : null;
  const loading = Boolean(client) && loadedData === null && !res.error;
  const unavailable = !client || Boolean(res.error) || loadedData?.provenance === "unavailable";
  const policy =
    policyOverride && policyOverride.client === client ? policyOverride.policy : loadedData?.policy;

  if (loading) {
    return (
      <Panel title="Sign-in policy">
        <p className="empty-note">Loading sign-in policy…</p>
      </Panel>
    );
  }
  if (unavailable || !policy) {
    return (
      <Panel title="Sign-in policy">
        <p className="unavailable-note">Sign-in policy unavailable from this source.</p>
      </Panel>
    );
  }

  const ssoProven = Boolean(policy.sso_admin_verified_at);
  const updatedDisplay = fmt(policy.updated_at);

  return (
    <Panel title="Sign-in policy">
      {notice ? (
        <p
          className={noticeIsError ? "unavailable-note" : "empty-note admin-notice-bar"}
          role="status"
        >
          {notice}
        </p>
      ) : null}

      <div className="admin-policy-layout">
        <div className="provider-form-fields">
          <div className="admin-policy-card">
            <div className="policy-toggle-row admin-switch-row">
              <span>
                <label htmlFor="policy-require-sso">Require SSO for sign-in</label>
                <small id="policy-require-sso-hint">
                  Hides the local password form on the login page. Rejected unless at least one
                  provider has a passing connection test and an admin has signed in via SSO.
                  Break-glass local admin sign-in stays reachable at <code>/login?local=1</code>.
                </small>
              </span>
              <input
                id="policy-require-sso"
                className="admin-switch"
                type="checkbox"
                checked={policy.require_sso}
                disabled={saving || !client}
                aria-describedby="policy-require-sso-hint"
                onChange={(e) => void applyUpdate({ requireSso: e.target.checked })}
              />
            </div>
            {!ssoProven ? (
              <p className="admin-guardrail-note">
                No admin has signed in via SSO yet for this tenant — required before Require SSO can
                be enabled.
              </p>
            ) : null}
          </div>

          <div className="admin-policy-card">
            <div className="policy-toggle-row admin-switch-row">
              <span>
                <label htmlFor="policy-allow-local-creation">Allow local user creation</label>
                <small id="policy-allow-local-creation-hint">
                  Off means invitations can only link SSO identities.
                </small>
              </span>
              <input
                id="policy-allow-local-creation"
                className="admin-switch"
                type="checkbox"
                checked={policy.allow_local_user_creation}
                disabled={saving || !client}
                aria-describedby="policy-allow-local-creation-hint"
                onChange={(e) => void applyUpdate({ allowLocalUserCreation: e.target.checked })}
              />
            </div>
          </div>

          <div className="admin-policy-card">
            <div className="policy-toggle-row admin-switch-row">
              <span>
                <label htmlFor="policy-require-mfa">Require MFA for all users</label>
                <small id="policy-require-mfa-hint">
                  Admins always require MFA. This extends the requirement to every local user.
                </small>
              </span>
              <input
                id="policy-require-mfa"
                className="admin-switch"
                type="checkbox"
                checked={policy.require_mfa_for_all_users}
                disabled={saving || !client}
                aria-describedby="policy-require-mfa-hint"
                onChange={(e) => void applyUpdate({ requireMfaForAllUsers: e.target.checked })}
              />
            </div>
          </div>

          <div className="admin-timeout-grid">
            <div className="provider-field">
              <label htmlFor="policy-idle-timeout">Idle session timeout (minutes)</label>
              <input
                id="policy-idle-timeout"
                type="number"
                min={1}
                placeholder="Default (30)"
                value={idleMinutesInput}
                disabled={saving || !client}
                onChange={(e) => setIdleMinutesInput(e.target.value)}
                onBlur={() =>
                  void applyUpdate({
                    idleTimeoutSeconds: minutesInputToSeconds(idleMinutesInput) ?? 0,
                  })
                }
              />
              <small>Blank uses the process default (30m).</small>
            </div>

            <div className="provider-field">
              <label htmlFor="policy-absolute-timeout">Absolute session timeout (minutes)</label>
              <input
                id="policy-absolute-timeout"
                type="number"
                min={1}
                placeholder="Default (720)"
                value={absoluteMinutesInput}
                disabled={saving || !client}
                onChange={(e) => setAbsoluteMinutesInput(e.target.value)}
                onBlur={() =>
                  void applyUpdate({
                    absoluteTimeoutSeconds: minutesInputToSeconds(absoluteMinutesInput) ?? 0,
                  })
                }
              />
              <small>Blank uses the process default (12h).</small>
            </div>
          </div>

          <p className="grant-line">
            {updatedDisplay === "—" ? "Never updated" : `Last updated ${updatedDisplay}`}
            {policy.sso_admin_verified_provider_config_id
              ? ` · SSO admin proof via ${policy.sso_admin_verified_provider_config_id}`
              : ""}
          </p>
        </div>

        <ProviderLoginPreview
          requireSso={policy.require_sso}
          extraButtons={[{ label: "Continue with SSO", iconHint: "okta" }]}
          caption="Preview of the login screen under this sign-in policy."
        />
      </div>
    </Panel>
  );
}
