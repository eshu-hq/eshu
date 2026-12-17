// pages/admin/OidcProviderFields.tsx
// OIDC field group for ProviderConfigDrawer (#4967): structured as Step 1
// (copy Redirect URI into Okta / IdP) and Step 2 (Issuer, Client ID,
// write-only Client secret, Group claim, plus collapsible Scopes).
import { CopyField } from "./CopyField";
import type { OidcFormState } from "./providerConfigForm";

export function OidcProviderFields({
  form,
  redirectUri,
  disabled,
  hasStoredSecret = false,
  onChange,
}: {
  readonly form: OidcFormState;
  readonly redirectUri: string;
  readonly disabled: boolean;
  readonly hasStoredSecret?: boolean;
  readonly onChange: (next: OidcFormState) => void;
}): React.JSX.Element {
  const isOkta = form.brandPreset === "okta";

  return (
    <div className="provider-form-fields">
      <div className="admin-step-card">
        <div className="admin-step-head">
          <span className="admin-step-num" aria-hidden="true">
            1
          </span>
          <span className="admin-step-title">
            {isOkta
              ? "Paste Redirect URI into Okta OIDC App"
              : "Register Redirect URI with your identity provider"}
          </span>
        </div>
        <p className="admin-step-path">
          {isOkta
            ? "Okta Admin → Applications → Create App Integration → OIDC → Web Application → Sign-in redirect URIs"
            : "Register this exact URL as the allowed sign-in redirect URI in your IdP."}
        </p>
        <CopyField label="Redirect URI" value={redirectUri} ariaLabel="OIDC redirect URI" />
      </div>

      <div className="admin-step-card">
        <div className="admin-step-head">
          <span className="admin-step-num" aria-hidden="true">
            2
          </span>
          <span className="admin-step-title">
            {isOkta ? "Connect Okta OIDC credentials" : "Connect to your identity provider"}
          </span>
        </div>
        <div className="provider-form-fields">
          <div className="provider-field">
            <span>{isOkta ? "Okta Issuer URL" : "Issuer"}</span>
            <input
              aria-label="Issuer"
              value={form.issuer}
              disabled={disabled}
              placeholder={
                isOkta ? "https://your-org.okta.com/oauth2/default" : "https://idp.example.com"
              }
              onChange={(e) => onChange({ ...form, issuer: e.target.value })}
            />
            {isOkta ? (
              <small>
                Found in Okta under Security → API → Authorization Servers (usually{" "}
                <code>/oauth2/default</code>).
              </small>
            ) : null}
          </div>
          <div className="provider-field">
            <span>Client ID</span>
            <input
              aria-label="Client ID"
              value={form.clientId}
              disabled={disabled}
              placeholder={isOkta ? "0oa…" : undefined}
              onChange={(e) => onChange({ ...form, clientId: e.target.value })}
            />
          </div>
          <div className="provider-field">
            <span>Client secret</span>
            {hasStoredSecret ? (
              <div className="admin-stored-secret-note">
                Stored secret encrypted on server — re-enter to save edits, or use Enable / Test on
                the provider row.
              </div>
            ) : null}
            <input
              aria-label="Client secret"
              type="password"
              autoComplete="new-password"
              value={form.clientSecret}
              disabled={disabled}
              placeholder="Write-only — re-enter to save changes"
              onChange={(e) => onChange({ ...form, clientSecret: e.target.value })}
            />
            <small>Never displayed after save. Required again when updating fields.</small>
          </div>
          <div className="provider-field">
            <span>Group claim</span>
            <input
              aria-label="Group claim"
              value={form.groupClaim}
              disabled={disabled}
              placeholder="groups"
              onChange={(e) => onChange({ ...form, groupClaim: e.target.value })}
            />
            <small>Claim used to map IdP groups to Eshu roles.</small>
          </div>

          <details className="admin-advanced-disclosure" open={Boolean(form.scopesText)}>
            <summary>Advanced (Scopes)</summary>
            <div className="provider-form-fields admin-advanced-body">
              <div className="provider-field">
                <span>Scopes</span>
                <input
                  aria-label="Scopes"
                  value={form.scopesText}
                  disabled={disabled}
                  placeholder="openid, profile, email"
                  onChange={(e) => onChange({ ...form, scopesText: e.target.value })}
                />
                <small>Comma-separated. Defaults to openid, profile, email.</small>
              </div>
            </div>
          </details>
        </div>
      </div>
    </div>
  );
}
