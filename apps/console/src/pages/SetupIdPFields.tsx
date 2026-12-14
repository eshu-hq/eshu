// SetupIdPFields.tsx — inline GitHub OAuth and Okta (OIDC/SAML) field groups
// for SetupIdPStep.tsx (#12778). Split out to keep every file well under the
// repository's 500-line cap.
import { CopyField } from "./admin/CopyField";
import {
  githubCallbackUri,
  oidcRedirectUri,
  samlAcsUrl,
  samlServiceProviderEntityId,
} from "../api/adminProviderConfig";

export type OktaProtocol = "oidc" | "saml";

export function splitCommaList(raw: string): readonly string[] {
  return raw
    .split(",")
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

export type GithubOwnerTeamValidation =
  | { readonly ok: true; readonly normalized: string }
  | { readonly ok: false; readonly error: string };

export function validateGithubOwnerTeam(
  rawTeam: string,
  allowedOrgsRaw: string,
): GithubOwnerTeamValidation {
  const normalized = rawTeam.trim().toLowerCase();
  if (normalized.length === 0) {
    return { ok: true, normalized: "" };
  }
  const parts = normalized.split("/");
  if (
    parts.length !== 2 ||
    parts[0].length === 0 ||
    parts[1].length === 0 ||
    /\s/.test(normalized)
  ) {
    return {
      ok: false,
      error:
        "Initial owner team must use org/team-slug format (for example, my-org/platform-admins) with no whitespace.",
    };
  }
  const allowedOrgs = new Set(splitCommaList(allowedOrgsRaw).map((o) => o.toLowerCase()));
  if (!allowedOrgs.has(parts[0])) {
    return {
      ok: false,
      error: `Initial owner team organization "${parts[0]}" must be listed in Allowed organizations.`,
    };
  }
  return { ok: true, normalized };
}

export interface SetupGithubFieldsProps {
  readonly baseUrl: string;
  readonly disabled: boolean;
  readonly displayLabel: string;
  readonly clientId: string;
  readonly clientSecret: string;
  readonly allowedOrgs: string;
  readonly ownerGroup: string;
  readonly ghBaseUrl: string;
  readonly ghApiBaseUrl: string;
  readonly onDisplayLabelChange: (v: string) => void;
  readonly onClientIdChange: (v: string) => void;
  readonly onClientSecretChange: (v: string) => void;
  readonly onAllowedOrgsChange: (v: string) => void;
  readonly onOwnerGroupChange: (v: string) => void;
  readonly onGhBaseUrlChange: (v: string) => void;
  readonly onGhApiBaseUrlChange: (v: string) => void;
}

export function SetupGithubFields(props: SetupGithubFieldsProps): React.JSX.Element {
  return (
    <div className="setup-idp-form">
      <div className="field">
        <label htmlFor="setup-gh-label">Display label</label>
        <div className="input-shell">
          <input
            id="setup-gh-label"
            type="text"
            maxLength={64}
            value={props.displayLabel}
            disabled={props.disabled}
            onChange={(e) => props.onDisplayLabelChange(e.target.value)}
          />
        </div>
      </div>
      <div className="field">
        <label htmlFor="setup-gh-client-id">GitHub client ID</label>
        <div className="input-shell">
          <input
            id="setup-gh-client-id"
            type="text"
            value={props.clientId}
            disabled={props.disabled}
            onChange={(e) => props.onClientIdChange(e.target.value)}
          />
        </div>
      </div>
      <div className="field">
        <label htmlFor="setup-gh-client-secret">GitHub client secret</label>
        <div className="input-shell">
          <input
            id="setup-gh-client-secret"
            type="password"
            autoComplete="new-password"
            value={props.clientSecret}
            disabled={props.disabled}
            onChange={(e) => props.onClientSecretChange(e.target.value)}
          />
        </div>
      </div>
      <div className="field">
        <label htmlFor="setup-gh-orgs">Allowed organizations</label>
        <div className="input-shell">
          <input
            id="setup-gh-orgs"
            type="text"
            placeholder="my-org, another-org"
            value={props.allowedOrgs}
            disabled={props.disabled}
            onChange={(e) => props.onAllowedOrgsChange(e.target.value)}
          />
        </div>
      </div>
      <div className="field">
        <label htmlFor="setup-gh-owner-group">Initial owner team (org/team-slug)</label>
        <div className="input-shell">
          <input
            id="setup-gh-owner-group"
            type="text"
            placeholder="my-org/platform-admins"
            value={props.ownerGroup}
            disabled={props.disabled}
            onChange={(e) => props.onOwnerGroupChange(e.target.value)}
          />
        </div>
      </div>
      <div className="field">
        <label htmlFor="setup-gh-base-url">Enterprise Server base URL (optional)</label>
        <div className="input-shell">
          <input
            id="setup-gh-base-url"
            type="text"
            placeholder="https://github.example.com"
            value={props.ghBaseUrl}
            disabled={props.disabled}
            onChange={(e) => props.onGhBaseUrlChange(e.target.value)}
          />
        </div>
      </div>
      <div className="field">
        <label htmlFor="setup-gh-api-url">Enterprise Server API URL (optional)</label>
        <div className="input-shell">
          <input
            id="setup-gh-api-url"
            type="text"
            placeholder="https://github.example.com/api/v3"
            value={props.ghApiBaseUrl}
            disabled={props.disabled}
            onChange={(e) => props.onGhApiBaseUrlChange(e.target.value)}
          />
        </div>
      </div>
      <CopyField
        label="Authorization callback URL"
        value={githubCallbackUri(props.baseUrl)}
        ariaLabel="GitHub callback URL"
      />
    </div>
  );
}

export interface SetupOktaFieldsProps {
  readonly baseUrl: string;
  readonly providerConfigId: string;
  readonly protocol: OktaProtocol;
  readonly disabled: boolean;
  readonly displayLabel: string;
  readonly ownerGroup: string;
  readonly issuer: string;
  readonly clientId: string;
  readonly clientSecret: string;
  readonly groupClaim: string;
  readonly metadataUrl: string;
  readonly metadataXml: string;
  readonly entityId: string;
  readonly groupAttribute: string;
  readonly spPrivateKey: string;
  readonly spCertificate: string;
  readonly onProtocolChange: (next: OktaProtocol) => void;
  readonly onDisplayLabelChange: (v: string) => void;
  readonly onOwnerGroupChange: (v: string) => void;
  readonly onIssuerChange: (v: string) => void;
  readonly onClientIdChange: (v: string) => void;
  readonly onClientSecretChange: (v: string) => void;
  readonly onGroupClaimChange: (v: string) => void;
  readonly onMetadataUrlChange: (v: string) => void;
  readonly onMetadataXmlChange: (v: string) => void;
  readonly onEntityIdChange: (v: string) => void;
  readonly onGroupAttributeChange: (v: string) => void;
  readonly onSpPrivateKeyChange: (v: string) => void;
  readonly onSpCertificateChange: (v: string) => void;
}

export function SetupOktaFields(props: SetupOktaFieldsProps): React.JSX.Element {
  return (
    <div className="setup-idp-form">
      <div className="seg" role="radiogroup" aria-label="Okta protocol">
        <button
          type="button"
          role="radio"
          aria-checked={props.protocol === "oidc"}
          className={props.protocol === "oidc" ? "active" : ""}
          disabled={props.disabled}
          onClick={() => props.onProtocolChange("oidc")}
        >
          OIDC
        </button>
        <button
          type="button"
          role="radio"
          aria-checked={props.protocol === "saml"}
          className={props.protocol === "saml" ? "active" : ""}
          disabled={props.disabled}
          onClick={() => props.onProtocolChange("saml")}
        >
          SAML
        </button>
      </div>
      <div className="field">
        <label htmlFor="setup-okta-label">Display label</label>
        <div className="input-shell">
          <input
            id="setup-okta-label"
            type="text"
            maxLength={64}
            value={props.displayLabel}
            disabled={props.disabled}
            onChange={(e) => props.onDisplayLabelChange(e.target.value)}
          />
        </div>
      </div>
      {props.protocol === "oidc" ? (
        <>
          <div className="field">
            <label htmlFor="setup-okta-issuer">Okta issuer URL</label>
            <div className="input-shell">
              <input
                id="setup-okta-issuer"
                type="text"
                placeholder="https://example.okta.com/oauth2/default"
                value={props.issuer}
                disabled={props.disabled}
                onChange={(e) => props.onIssuerChange(e.target.value)}
              />
            </div>
          </div>
          <div className="field">
            <label htmlFor="setup-okta-client-id">Okta client ID</label>
            <div className="input-shell">
              <input
                id="setup-okta-client-id"
                type="text"
                value={props.clientId}
                disabled={props.disabled}
                onChange={(e) => props.onClientIdChange(e.target.value)}
              />
            </div>
          </div>
          <div className="field">
            <label htmlFor="setup-okta-client-secret">Okta client secret</label>
            <div className="input-shell">
              <input
                id="setup-okta-client-secret"
                type="password"
                autoComplete="new-password"
                value={props.clientSecret}
                disabled={props.disabled}
                onChange={(e) => props.onClientSecretChange(e.target.value)}
              />
            </div>
          </div>
          <div className="field">
            <label htmlFor="setup-okta-group-claim">Group claim</label>
            <div className="input-shell">
              <input
                id="setup-okta-group-claim"
                type="text"
                value={props.groupClaim}
                disabled={props.disabled}
                onChange={(e) => props.onGroupClaimChange(e.target.value)}
              />
            </div>
          </div>
          <CopyField
            label="Redirect URI"
            value={oidcRedirectUri(props.baseUrl)}
            ariaLabel="Okta OIDC redirect URI"
          />
        </>
      ) : (
        <>
          <div className="field">
            <label htmlFor="setup-okta-meta-url">IdP metadata URL</label>
            <div className="input-shell">
              <input
                id="setup-okta-meta-url"
                type="text"
                placeholder="https://example.okta.com/app/metadata"
                value={props.metadataUrl}
                disabled={props.disabled}
                onChange={(e) => props.onMetadataUrlChange(e.target.value)}
              />
            </div>
          </div>
          <div className="field">
            <label htmlFor="setup-okta-meta-xml">Or paste IdP metadata XML</label>
            <textarea
              id="setup-okta-meta-xml"
              className="setup-textarea"
              rows={3}
              value={props.metadataXml}
              disabled={props.disabled}
              onChange={(e) => props.onMetadataXmlChange(e.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="setup-okta-entity-id">IdP entity ID</label>
            <div className="input-shell">
              <input
                id="setup-okta-entity-id"
                type="text"
                value={props.entityId}
                disabled={props.disabled}
                onChange={(e) => props.onEntityIdChange(e.target.value)}
              />
            </div>
          </div>
          <div className="field">
            <label htmlFor="setup-okta-group-attr">Group attribute</label>
            <div className="input-shell">
              <input
                id="setup-okta-group-attr"
                type="text"
                value={props.groupAttribute}
                disabled={props.disabled}
                onChange={(e) => props.onGroupAttributeChange(e.target.value)}
              />
            </div>
          </div>
          <div className="field">
            <label htmlFor="setup-okta-sp-key">SP private key (PEM)</label>
            <textarea
              id="setup-okta-sp-key"
              className="setup-textarea"
              rows={2}
              value={props.spPrivateKey}
              disabled={props.disabled}
              onChange={(e) => props.onSpPrivateKeyChange(e.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="setup-okta-sp-cert">SP certificate (PEM)</label>
            <textarea
              id="setup-okta-sp-cert"
              className="setup-textarea"
              rows={2}
              value={props.spCertificate}
              disabled={props.disabled}
              onChange={(e) => props.onSpCertificateChange(e.target.value)}
            />
          </div>
          <CopyField
            label="SP entity ID"
            value={samlServiceProviderEntityId(props.baseUrl, props.providerConfigId)}
            ariaLabel="Okta SAML SP entity ID"
          />
          <CopyField
            label="ACS URL"
            value={samlAcsUrl(props.baseUrl, props.providerConfigId)}
            ariaLabel="Okta SAML ACS URL"
          />
        </>
      )}
      <div className="field">
        <label htmlFor="setup-okta-owner-group">Initial owner Okta group (optional)</label>
        <div className="input-shell">
          <input
            id="setup-okta-owner-group"
            type="text"
            placeholder="eshu-owners"
            value={props.ownerGroup}
            disabled={props.disabled}
            onChange={(e) => props.onOwnerGroupChange(e.target.value)}
          />
        </div>
      </div>
    </div>
  );
}
