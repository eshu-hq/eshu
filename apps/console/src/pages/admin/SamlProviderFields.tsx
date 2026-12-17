// pages/admin/SamlProviderFields.tsx
// SAML field group for ProviderConfigDrawer (#4967): structured as Step 1
// (copy SP Entity ID & ACS URL into Okta / IdP) and Step 2 (IdP metadata URL
// or XML, Entity ID, Group attribute, and write-only SP signing material).
import { CopyField } from "./CopyField";
import type { SamlFormState } from "./providerConfigForm";

export function SamlProviderFields({
  form,
  serviceProviderEntityId,
  acsUrl,
  disabled,
  hasStoredSecret = false,
  onChange,
}: {
  readonly form: SamlFormState;
  readonly serviceProviderEntityId: string;
  readonly acsUrl: string;
  readonly disabled: boolean;
  readonly hasStoredSecret?: boolean;
  readonly onChange: (next: SamlFormState) => void;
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
              ? "Paste ACS URL & Audience URI into Okta SAML 2.0 App"
              : "Register SP values in your SAML IdP"}
          </span>
        </div>
        <p className="admin-step-path">
          {isOkta
            ? "Okta Admin → Applications → Create App Integration → SAML 2.0 → Configure SAML"
            : "Register these exact Service Provider values in your SAML identity provider."}
        </p>
        <div className="provider-form-fields">
          <CopyField
            label={isOkta ? "Single sign-on URL (ACS)" : "ACS URL"}
            value={acsUrl}
            ariaLabel="SAML ACS URL"
          />
          <CopyField
            label={isOkta ? "Audience URI (SP entity ID)" : "SP entity ID"}
            value={serviceProviderEntityId}
            ariaLabel="SAML SP entity ID"
          />
        </div>
      </div>

      <div className="admin-step-card">
        <div className="admin-step-head">
          <span className="admin-step-num" aria-hidden="true">
            2
          </span>
          <span className="admin-step-title">
            {isOkta ? "Paste Okta SAML metadata & SP keypair" : "Connect to your SAML IdP"}
          </span>
        </div>
        <div className="provider-form-fields">
          <div className="provider-field">
            <span>IdP metadata URL</span>
            <input
              aria-label="IdP metadata URL"
              value={form.metadataUrl}
              disabled={disabled}
              placeholder={
                isOkta
                  ? "https://your-org.okta.com/app/exk…/sso/saml/metadata"
                  : "https://idp.example.com/metadata"
              }
              onChange={(e) => onChange({ ...form, metadataUrl: e.target.value })}
            />
          </div>
          <div className="provider-field">
            <span>Or paste IdP metadata XML</span>
            <textarea
              aria-label="IdP metadata XML"
              value={form.metadataXml}
              disabled={disabled}
              rows={3}
              placeholder="<EntityDescriptor …>"
              onChange={(e) => onChange({ ...form, metadataXml: e.target.value })}
            />
            <small>Provide either a metadata URL or pasted XML.</small>
          </div>
          <div className="provider-field">
            <span>IdP entity ID</span>
            <input
              aria-label="IdP entity ID"
              value={form.entityId}
              disabled={disabled}
              placeholder={isOkta ? "http://www.okta.com/exk…" : undefined}
              onChange={(e) => onChange({ ...form, entityId: e.target.value })}
            />
          </div>
          <div className="provider-field">
            <span>Group attribute</span>
            <input
              aria-label="Group attribute"
              value={form.groupAttribute}
              disabled={disabled}
              placeholder="groups"
              onChange={(e) => onChange({ ...form, groupAttribute: e.target.value })}
            />
          </div>
          {hasStoredSecret ? (
            <div className="admin-stored-secret-note">
              SP signing material is stored encrypted on server — re-enter PEMs to save edits, or
              use Enable / Test on the provider row.
            </div>
          ) : null}
          <div className="provider-field">
            <span>SP private key</span>
            <textarea
              aria-label="SP private key"
              value={form.spPrivateKey}
              disabled={disabled}
              rows={3}
              placeholder="Write-only PEM — re-enter to save changes"
              onChange={(e) => onChange({ ...form, spPrivateKey: e.target.value })}
            />
          </div>
          <div className="provider-field">
            <span>SP certificate</span>
            <textarea
              aria-label="SP certificate"
              value={form.spCertificate}
              disabled={disabled}
              rows={3}
              placeholder="Write-only PEM — re-enter to save changes"
              onChange={(e) => onChange({ ...form, spCertificate: e.target.value })}
            />
            <small>
              Signing material is never displayed after save. Required again when updating fields.
            </small>
          </div>
        </div>
      </div>
    </div>
  );
}
