// pages/admin/ProviderConfigDrawer.tsx
// Split-pane guided Add/Edit drawer for a DB-backed identity provider config
// (#4967, consumes the #4966 CRUD API). Pairs a 3-step setup studio (Step 1:
// Register URLs in GitHub/Okta/IdP, Step 2: Connect credentials & branding,
// Step 3: Verify & Activate) with a live Clerk-style Sign-In card preview.
import { useRef, useState } from "react";

import { GithubProviderFields } from "./GithubProviderFields";
import { OidcProviderFields } from "./OidcProviderFields";
import {
  emptyOidcForm,
  emptySamlForm,
  emptyGithubForm,
  oidcFormFromExisting,
  samlFormFromExisting,
  githubFormFromExisting,
  buildOidcInput,
  buildSamlInput,
  buildGithubInput,
  oidcFormValid,
  samlFormValid,
  githubFormValid,
  brandPresetCompatible,
  defaultDisplayLabelPlaceholder,
} from "./providerConfigForm";
import type { OidcFormState, SamlFormState, GithubFormState } from "./providerConfigForm";
import { ProviderLoginPreview } from "./ProviderLoginPreview";
import { SamlProviderFields } from "./SamlProviderFields";
import "./adminIdentityStudio.css";
import type {
  AdminProviderConfigItem,
  ProviderBrandPresetWrite,
  ProviderConfigFormKind,
  ProviderConfigInput,
} from "../../api/adminProviderConfig";
import {
  createProviderConfig,
  updateProviderConfig,
  enableProviderConfig,
  testProviderConfigConnection,
  newClientProviderConfigId,
  oidcRedirectUri,
  githubCallbackUri,
  samlAcsUrl,
  samlServiceProviderEntityId,
  toFormKind,
} from "../../api/adminProviderConfig";
import type { EshuApiClient } from "../../api/client";
import { Badge } from "../../components/atoms";
import { useModalBehavior } from "../../hooks/useModalBehavior";

function missingFieldsHint(
  kind: ProviderConfigFormKind,
  oidc: OidcFormState,
  github: GithubFormState,
  saml: SamlFormState,
): string {
  const missing: string[] = [];
  if (kind === "oidc") {
    if (!oidc.issuer.trim()) missing.push("Issuer");
    if (!oidc.clientId.trim()) missing.push("Client ID");
    if (!oidc.clientSecret.trim()) missing.push("Client secret");
  } else if (kind === "github") {
    if (!github.clientId.trim()) missing.push("Client ID");
    if (!github.clientSecret.trim()) missing.push("Client secret");
    if (
      github.allowedOrgsText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean).length === 0
    ) {
      missing.push("Allowed organizations");
    }
  } else {
    if (!saml.entityId.trim()) missing.push("IdP entity ID");
    if (!saml.metadataUrl.trim() && !saml.metadataXml.trim()) missing.push("IdP metadata");
    if (!saml.spPrivateKey.trim()) missing.push("SP private key");
    if (!saml.spCertificate.trim()) missing.push("SP certificate");
  }
  return missing.length > 0 ? `Required to test or save: ${missing.join(", ")}.` : "";
}

export function ProviderConfigDrawer({
  client,
  baseUrl,
  existing,
  initialKind,
  initialBrandPreset,
  onClose,
  onSaved,
}: {
  readonly client: EshuApiClient;
  readonly baseUrl: string;
  readonly existing?: AdminProviderConfigItem;
  readonly initialKind?: ProviderConfigFormKind;
  readonly initialBrandPreset?: ProviderBrandPresetWrite;
  readonly onClose: () => void;
  readonly onSaved: () => void;
}): React.JSX.Element {
  const resolvedInitialKind: ProviderConfigFormKind = existing
    ? toFormKind(existing.provider_kind)
    : (initialKind ?? "oidc");
  const presetForCreate: ProviderBrandPresetWrite =
    !existing &&
    initialBrandPreset &&
    brandPresetCompatible(resolvedInitialKind, initialBrandPreset)
      ? initialBrandPreset
      : "";

  const [kind, setKind] = useState<ProviderConfigFormKind>(resolvedInitialKind);
  const [providerConfigId] = useState(
    () => existing?.provider_config_id ?? newClientProviderConfigId(),
  );
  const [exists, setExists] = useState(Boolean(existing));
  const [status, setStatus] = useState(existing?.status ?? "draft");
  const [oidcForm, setOidcForm] = useState<OidcFormState>(() =>
    existing && toFormKind(existing.provider_kind) === "oidc"
      ? oidcFormFromExisting(existing)
      : { ...emptyOidcForm, brandPreset: resolvedInitialKind === "oidc" ? presetForCreate : "" },
  );
  const [samlForm, setSamlForm] = useState<SamlFormState>(() =>
    existing && toFormKind(existing.provider_kind) === "saml"
      ? samlFormFromExisting(existing)
      : { ...emptySamlForm, brandPreset: resolvedInitialKind === "saml" ? presetForCreate : "" },
  );
  const [githubForm, setGithubForm] = useState<GithubFormState>(() =>
    existing && toFormKind(existing.provider_kind) === "github"
      ? githubFormFromExisting(existing)
      : {
          ...emptyGithubForm,
          brandPreset: resolvedInitialKind === "github" ? presetForCreate : "",
        },
  );
  const [testResult, setTestResult] = useState<{ ok: boolean; detail?: string } | null>(null);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const drawerRef = useRef<HTMLElement>(null);

  useModalBehavior(closeRef, onClose);

  function trapFocus(event: React.KeyboardEvent): void {
    if (event.key !== "Tab") return;
    const root = drawerRef.current;
    if (root === null) return;
    const focusables = root.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])',
    );
    if (focusables.length === 0) return;
    const first = focusables[0];
    const last = focusables[focusables.length - 1];
    const active = root.ownerDocument.activeElement;
    if (event.shiftKey && active === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && active === last) {
      event.preventDefault();
      first.focus();
    }
  }

  function formValid(): boolean {
    if (kind === "oidc") return oidcFormValid(oidcForm);
    if (kind === "github") return githubFormValid(githubForm);
    return samlFormValid(samlForm);
  }
  const valid = formValid();

  function currentInput(): ProviderConfigInput {
    if (kind === "oidc") return buildOidcInput(oidcForm, providerConfigId, baseUrl);
    if (kind === "github") return buildGithubInput(githubForm, providerConfigId, baseUrl);
    return buildSamlInput(samlForm, providerConfigId, baseUrl);
  }

  async function saveDraft(): Promise<boolean> {
    const input = currentInput();
    const outcome = exists
      ? await updateProviderConfig(client, providerConfigId, input)
      : await createProviderConfig(client, input);
    if (!outcome.ok) {
      setNotice(outcome.errorMessage ?? "Failed to save the provider config.");
      return false;
    }
    setExists(true);
    setStatus("draft");
    return true;
  }

  async function onRunTest(): Promise<void> {
    setTesting(true);
    setNotice(null);
    setTestResult(null);
    const saved = await saveDraft();
    if (!saved) {
      setTesting(false);
      return;
    }
    const result = await testProviderConfigConnection(client, providerConfigId);
    setTestResult({ ok: result.ok, detail: result.detail });
    setTesting(false);
    onSaved();
  }

  async function onSave(): Promise<void> {
    setSaving(true);
    setNotice(null);
    // When onRunTest just saved these exact form values and passed (any field
    // edit resets testResult to null), skip a redundant second saveDraft() so
    // we activate the already-tested revision directly without creating an
    // untested revision.
    if (testResult?.ok && exists) {
      const enableOutcome = await enableProviderConfig(client, providerConfigId);
      if (enableOutcome.ok) {
        setStatus(enableOutcome.result?.status ?? "active");
        setNotice("Saved and enabled — the SSO button will appear on the login page.");
      } else {
        setNotice(
          enableOutcome.errorMessage ??
            "Saved as draft — enabling failed. Run a test sign-in again and retry.",
        );
      }
      setSaving(false);
      onSaved();
      return;
    }

    const saved = await saveDraft();
    if (!saved) {
      setSaving(false);
      return;
    }
    setNotice("Saved as draft. Run a test sign-in before this provider can be enabled.");
    setSaving(false);
    onSaved();
  }

  const redirectUri = oidcRedirectUri(baseUrl);
  const githubCallback = githubCallbackUri(baseUrl);
  const acsUrl = samlAcsUrl(baseUrl, providerConfigId);
  const spEntityId = samlServiceProviderEntityId(baseUrl, providerConfigId);
  const busy = saving || testing;

  const activeBranding =
    kind === "oidc"
      ? { displayLabel: oidcForm.displayLabel, brandPreset: oidcForm.brandPreset }
      : kind === "github"
        ? { displayLabel: githubForm.displayLabel, brandPreset: githubForm.brandPreset }
        : { displayLabel: samlForm.displayLabel, brandPreset: samlForm.brandPreset };

  function selectKind(nextKind: ProviderConfigFormKind): void {
    if (nextKind === kind) return;
    setKind(nextKind);
    setTestResult(null);
    setNotice(null);
  }

  function updateBranding(patch: {
    displayLabel?: string;
    brandPreset?: ProviderBrandPresetWrite;
  }): void {
    if (kind === "oidc") {
      setOidcForm((prev) => ({ ...prev, ...patch }));
    } else if (kind === "github") {
      setGithubForm((prev) => ({ ...prev, ...patch }));
    } else {
      setSamlForm((prev) => ({ ...prev, ...patch }));
    }
    setTestResult(null);
  }

  const validationHint = !valid ? missingFieldsHint(kind, oidcForm, githubForm, samlForm) : "";

  return (
    <>
      <div className="drawer-scrim" onClick={onClose} />
      <aside
        ref={drawerRef}
        className="drawer admin-provider-drawer"
        role="dialog"
        aria-modal="true"
        aria-label={existing ? "Edit provider" : "Add provider"}
        onKeyDown={trapFocus}
      >
        <div className="drawer-head">
          <div>
            <div className="insp-kind">{existing ? "Edit provider" : "Add provider"}</div>
            <div className="admin-drawer-subhead">
              <Badge tone={status === "active" ? "teal" : "neutral"}>{status}</Badge>
              {existing ? <span className="mono admin-drawer-id">{providerConfigId}</span> : null}
            </div>
          </div>
          <button
            ref={closeRef}
            className="drawer-close"
            onClick={onClose}
            aria-label="Close"
            type="button"
          >
            ✕
          </button>
        </div>

        <div className="drawer-body admin-drawer-studio">
          <div className="admin-drawer-main">
            {existing ? null : (
              <div className="seg" role="radiogroup" aria-label="Provider kind">
                <button
                  type="button"
                  role="radio"
                  aria-checked={kind === "oidc"}
                  className={kind === "oidc" ? "active" : ""}
                  disabled={busy}
                  onClick={() => selectKind("oidc")}
                >
                  OIDC
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={kind === "saml"}
                  className={kind === "saml" ? "active" : ""}
                  disabled={busy}
                  onClick={() => selectKind("saml")}
                >
                  SAML
                </button>
                <button
                  type="button"
                  role="radio"
                  aria-checked={kind === "github"}
                  className={kind === "github" ? "active" : ""}
                  disabled={busy}
                  onClick={() => selectKind("github")}
                >
                  GitHub
                </button>
              </div>
            )}

            {kind === "oidc" ? (
              <OidcProviderFields
                form={oidcForm}
                redirectUri={redirectUri}
                disabled={busy}
                hasStoredSecret={Boolean(existing?.has_secret)}
                onChange={(next) => {
                  setOidcForm(next);
                  setTestResult(null);
                }}
              />
            ) : kind === "github" ? (
              <GithubProviderFields
                form={githubForm}
                callbackUri={githubCallback}
                disabled={busy}
                hasStoredSecret={Boolean(existing?.has_secret)}
                onChange={(next) => {
                  setGithubForm(next);
                  setTestResult(null);
                }}
              />
            ) : (
              <SamlProviderFields
                form={samlForm}
                serviceProviderEntityId={spEntityId}
                acsUrl={acsUrl}
                disabled={busy}
                hasStoredSecret={Boolean(existing?.has_secret)}
                onChange={(next) => {
                  setSamlForm(next);
                  setTestResult(null);
                }}
              />
            )}

            <div className="admin-step-card">
              <div className="admin-step-head">
                <span className="admin-step-num" aria-hidden="true">
                  3
                </span>
                <span className="admin-step-title">Login button branding &amp; activation</span>
              </div>
              <div className="provider-form-fields">
                <div className="provider-field">
                  <span>Display label</span>
                  <input
                    aria-label="Display label"
                    maxLength={64}
                    value={activeBranding.displayLabel}
                    disabled={busy}
                    placeholder={defaultDisplayLabelPlaceholder(kind, activeBranding.brandPreset)}
                    onChange={(e) => updateBranding({ displayLabel: e.target.value })}
                  />
                  <small>
                    Shown on the sign-in button (up to 64 characters). Leave blank for default.
                  </small>
                </div>
                <div className="provider-field">
                  <span>Brand preset</span>
                  <select
                    aria-label="Brand preset"
                    value={activeBranding.brandPreset}
                    disabled={busy}
                    onChange={(e) =>
                      updateBranding({ brandPreset: e.target.value as ProviderBrandPresetWrite })
                    }
                  >
                    <option value="">Default / Auto</option>
                    <option value="github" disabled={!brandPresetCompatible(kind, "github")}>
                      GitHub
                    </option>
                    <option value="okta" disabled={!brandPresetCompatible(kind, "okta")}>
                      Okta
                    </option>
                    <option value="oidc" disabled={!brandPresetCompatible(kind, "oidc")}>
                      OIDC
                    </option>
                    <option value="saml" disabled={!brandPresetCompatible(kind, "saml")}>
                      SAML
                    </option>
                  </select>
                  <small>Selects the brand icon displayed on the login page.</small>
                </div>

                {testResult ? (
                  <p className="empty-note provider-test-result" role="status">
                    <Badge tone={testResult.ok ? "teal" : "crit"}>
                      {testResult.ok ? "Test sign-in passed" : "Test sign-in failed"}
                    </Badge>
                    {testResult.detail ? ` ${testResult.detail}` : ""}
                  </p>
                ) : null}

                {notice ? (
                  <p className="empty-note" role="status">
                    {notice}
                  </p>
                ) : null}

                {validationHint ? <p className="admin-validation-hint">{validationHint}</p> : null}

                <div className="row wrap" style={{ gap: 8 }}>
                  <button
                    type="button"
                    className="btn-ghost"
                    disabled={!valid || busy}
                    onClick={() => void onRunTest()}
                  >
                    {testing ? "Testing…" : "Run test sign-in"}
                  </button>
                  <button
                    type="button"
                    className="btn-ghost active"
                    disabled={!valid || busy}
                    onClick={() => void onSave()}
                  >
                    {saving ? "Saving…" : "Save"}
                  </button>
                </div>
              </div>
            </div>
          </div>

          <div className="admin-drawer-preview-col">
            <ProviderLoginPreview
              kind={kind}
              displayLabel={activeBranding.displayLabel}
              brandPreset={activeBranding.brandPreset}
              status={status}
              caption="Updates live as you edit Display label or Brand preset."
            />
          </div>
        </div>
      </aside>
    </>
  );
}
