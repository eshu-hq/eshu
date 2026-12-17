// pages/admin/GithubProviderFields.tsx
// GitHub field group for ProviderConfigDrawer (issue #5166, F-5): structured as
// Step 1 (register callback in GitHub OAuth App) and Step 2 (connect client ID,
// write-only client secret, required org allow-list, plus collapsible Advanced
// GitHub Enterprise Server / Scopes fields).
import { CopyField } from "./CopyField";
import type { GithubFormState } from "./providerConfigForm";

export function GithubProviderFields({
  form,
  callbackUri,
  disabled,
  hasStoredSecret = false,
  onChange,
}: {
  readonly form: GithubFormState;
  readonly callbackUri: string;
  readonly disabled: boolean;
  readonly hasStoredSecret?: boolean;
  readonly onChange: (next: GithubFormState) => void;
}): React.JSX.Element {
  return (
    <div className="provider-form-fields">
      <div className="admin-step-card">
        <div className="admin-step-head">
          <span className="admin-step-num" aria-hidden="true">
            1
          </span>
          <span className="admin-step-title">Register callback in GitHub OAuth App</span>
        </div>
        <p className="admin-step-path">
          GitHub → Settings → Developer settings → OAuth Apps → Authorization callback URL
        </p>
        <CopyField
          label="Authorization callback URL"
          value={callbackUri}
          ariaLabel="GitHub callback URL"
        />
      </div>

      <div className="admin-step-card">
        <div className="admin-step-head">
          <span className="admin-step-num" aria-hidden="true">
            2
          </span>
          <span className="admin-step-title">Connect to GitHub</span>
        </div>
        <div className="provider-form-fields">
          <div className="provider-field">
            <span>Client ID</span>
            <input
              aria-label="GitHub client ID"
              value={form.clientId}
              disabled={disabled}
              placeholder="Ov23li…"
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
              aria-label="GitHub client secret"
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
            <span>Allowed organizations</span>
            <input
              aria-label="Allowed organizations"
              value={form.allowedOrgsText}
              disabled={disabled}
              placeholder="my-org, another-org"
              onChange={(e) => onChange({ ...form, allowedOrgsText: e.target.value })}
            />
            <small>
              Comma-separated. Required — a user must belong to one of these GitHub organizations to
              sign in.
            </small>
          </div>

          <details
            className="admin-advanced-disclosure"
            open={Boolean(form.scopesText || form.baseUrl || form.apiBaseUrl)}
          >
            <summary>Advanced (Scopes &amp; GitHub Enterprise Server)</summary>
            <div className="provider-form-fields admin-advanced-body">
              <div className="provider-field">
                <span>Scopes</span>
                <input
                  aria-label="GitHub scopes"
                  value={form.scopesText}
                  disabled={disabled}
                  placeholder="read:org, user:email"
                  onChange={(e) => onChange({ ...form, scopesText: e.target.value })}
                />
                <small>Comma-separated. Defaults to read:org and user:email when left blank.</small>
              </div>
              <div className="provider-field">
                <span>Enterprise Server base URL</span>
                <input
                  aria-label="GitHub base URL"
                  value={form.baseUrl}
                  disabled={disabled}
                  placeholder="https://github.example.com (blank for github.com)"
                  onChange={(e) => onChange({ ...form, baseUrl: e.target.value })}
                />
                <small>Only for GitHub Enterprise Server. Leave blank for github.com.</small>
              </div>
              <div className="provider-field">
                <span>Enterprise Server API URL</span>
                <input
                  aria-label="GitHub API base URL"
                  value={form.apiBaseUrl}
                  disabled={disabled}
                  placeholder="https://github.example.com/api/v3 (blank for github.com)"
                  onChange={(e) => onChange({ ...form, apiBaseUrl: e.target.value })}
                />
                <small>Only for GitHub Enterprise Server. Leave blank for github.com.</small>
              </div>
            </div>
          </details>
        </div>
      </div>
    </div>
  );
}
