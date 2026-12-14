// SetupIdPStep.tsx — wizard step 4 (optional sign-in provider onboarding,
// #12778). Runs under the authenticated owner session issued by step 3
// (defer_seal=true). Loads any already-configured providers (declarative /
// env-managed or previously created), offers Local users only, GitHub OAuth,
// or Okta (OIDC or SAML) with optional initial owner group mapping, runs
// Test Connection + Enable, and delegates final setup sealing
// (POST /api/v0/auth/setup/complete) to onFinish().
import { useState } from "react";

import { ProviderBrandIcon } from "./ProviderBrandIcon";
import { SetupGithubFields, SetupOktaFields } from "./SetupIdPFields";
import type { OktaProtocol } from "./SetupIdPFields";
import { createIdPGroupMapping } from "../api/adminConsole";
import {
  createProviderConfig,
  deriveProviderLabel,
  enableProviderConfig,
  githubCallbackUri,
  loadProviderConfigs,
  newClientProviderConfigId,
  oidcRedirectUri,
  samlAcsUrl,
  samlServiceProviderEntityId,
  testProviderConfigConnection,
  toFormKind,
  updateProviderConfig,
} from "../api/adminProviderConfig";
import type { ProviderConfigInput } from "../api/adminProviderConfig";
import type { EshuApiClient } from "../api/client";
import { useAsyncResource } from "../hooks/useAsyncResource";

export type SetupIdPChoice = "local" | "github" | "okta";

export interface SetupIdPStepProps {
  readonly client: EshuApiClient;
  readonly baseUrl: string;
  readonly choice: SetupIdPChoice;
  readonly busy: boolean;
  readonly onChoiceChange: (next: SetupIdPChoice) => void;
  readonly onFinish: () => Promise<void>;
  readonly headingRef: React.RefObject<HTMLHeadingElement | null>;
}

function splitCommaList(raw: string): readonly string[] {
  return raw
    .split(",")
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

export function SetupIdPStep({
  client,
  baseUrl,
  choice,
  busy,
  onChoiceChange,
  onFinish,
  headingRef,
}: SetupIdPStepProps): React.JSX.Element {
  const effectiveBaseUrl =
    baseUrl.trim().length > 0 ? baseUrl : (globalThis.location?.origin ?? "");
  const [refreshKey, setRefreshKey] = useState(0);
  const providersState = useAsyncResource(() => loadProviderConfigs(client), [client, refreshKey], {
    enabled: true,
    fallbackError: "Failed to load providers.",
  });
  const existingProviders =
    providersState.data?.provenance === "live" ? providersState.data.items : [];
  const [oktaProtocol, setOktaProtocol] = useState<OktaProtocol>("oidc");
  const [providerConfigId, setProviderConfigId] = useState<string>(() =>
    newClientProviderConfigId(),
  );
  const [draftCreated, setDraftCreated] = useState(false);

  const [displayLabel, setDisplayLabel] = useState("GitHub");
  const [ownerGroup, setOwnerGroup] = useState("");

  const [ghClientId, setGhClientId] = useState("");
  const [ghClientSecret, setGhClientSecret] = useState("");
  const [ghAllowedOrgs, setGhAllowedOrgs] = useState("");
  const [ghBaseUrl, setGhBaseUrl] = useState("");
  const [ghApiBaseUrl, setGhApiBaseUrl] = useState("");

  const [oktaIssuer, setOktaIssuer] = useState("");
  const [oktaClientId, setOktaClientId] = useState("");
  const [oktaClientSecret, setOktaClientSecret] = useState("");
  const [oktaGroupClaim, setOktaGroupClaim] = useState("groups");

  const [samlMetadataUrl, setSamlMetadataUrl] = useState("");
  const [samlMetadataXml, setSamlMetadataXml] = useState("");
  const [samlEntityId, setSamlEntityId] = useState("");
  const [samlGroupAttribute, setSamlGroupAttribute] = useState("groups");
  const [samlPrivateKey, setSamlPrivateKey] = useState("");
  const [samlCertificate, setSamlCertificate] = useState("");

  const [testing, setTesting] = useState(false);
  const [enabling, setEnabling] = useState(false);
  const [testResult, setTestResult] = useState<{ ok: boolean; detail?: string } | null>(null);
  const [stepNotice, setStepNotice] = useState<string | null>(null);

  function resetDraftForSelection(nextChoice: SetupIdPChoice, nextProto?: OktaProtocol): void {
    setProviderConfigId(newClientProviderConfigId());
    setDraftCreated(false);
    setTestResult(null);
    setStepNotice(null);
    setOwnerGroup("");
    if (nextChoice === "github") {
      setDisplayLabel("GitHub");
    } else if (nextChoice === "okta") {
      setDisplayLabel("Okta");
      if (nextProto) setOktaProtocol(nextProto);
    }
  }

  function handleSelectChoice(next: SetupIdPChoice): void {
    onChoiceChange(next);
    resetDraftForSelection(next);
  }

  function handleSelectOktaProtocol(proto: OktaProtocol): void {
    if (proto === oktaProtocol) return;
    setOktaProtocol(proto);
    resetDraftForSelection("okta", proto);
  }

  function clearTestResult(): void {
    setTestResult(null);
    setStepNotice(null);
  }

  function formValid(): boolean {
    if (choice === "github") {
      return (
        ghClientId.trim().length > 0 &&
        ghClientSecret.trim().length > 0 &&
        splitCommaList(ghAllowedOrgs).length > 0
      );
    }
    if (choice === "okta" && oktaProtocol === "oidc") {
      return (
        oktaIssuer.trim().length > 0 &&
        oktaClientId.trim().length > 0 &&
        oktaClientSecret.trim().length > 0
      );
    }
    if (choice === "okta" && oktaProtocol === "saml") {
      const hasMeta = samlMetadataUrl.trim().length > 0 || samlMetadataXml.trim().length > 0;
      return (
        samlEntityId.trim().length > 0 &&
        hasMeta &&
        samlPrivateKey.trim().length > 0 &&
        samlCertificate.trim().length > 0
      );
    }
    return false;
  }

  function buildInput(): ProviderConfigInput {
    const label = displayLabel.trim();
    if (choice === "github") {
      return {
        kind: "github",
        providerConfigId,
        displayLabel: label || "GitHub",
        brandPreset: "github",
        clientId: ghClientId.trim(),
        clientSecret: ghClientSecret,
        baseUrl: ghBaseUrl.trim(),
        apiBaseUrl: ghApiBaseUrl.trim(),
        scopes: [],
        allowedOrgs: splitCommaList(ghAllowedOrgs),
        redirectUrl: githubCallbackUri(effectiveBaseUrl),
      };
    }
    if (oktaProtocol === "oidc") {
      return {
        kind: "oidc",
        providerConfigId,
        displayLabel: label || "Okta",
        brandPreset: "okta",
        issuer: oktaIssuer.trim(),
        clientId: oktaClientId.trim(),
        clientSecret: oktaClientSecret,
        scopes: ["openid", "profile", "email"],
        groupClaim: oktaGroupClaim.trim() || "groups",
        redirectUrl: oidcRedirectUri(effectiveBaseUrl),
      };
    }
    return {
      kind: "saml",
      providerConfigId,
      displayLabel: label || "Okta",
      brandPreset: "okta",
      metadataUrl: samlMetadataUrl.trim(),
      metadataXml: samlMetadataXml.trim(),
      entityId: samlEntityId.trim(),
      groupAttribute: samlGroupAttribute.trim() || "groups",
      serviceProviderEntityId: samlServiceProviderEntityId(effectiveBaseUrl, providerConfigId),
      serviceProviderAcsUrl: samlAcsUrl(effectiveBaseUrl, providerConfigId),
      spPrivateKey: samlPrivateKey,
      spCertificate: samlCertificate,
    };
  }

  async function handleTestConnection(): Promise<void> {
    setTesting(true);
    setStepNotice(null);
    setTestResult(null);
    const input = buildInput();
    const outcome = draftCreated
      ? await updateProviderConfig(client, providerConfigId, input)
      : await createProviderConfig(client, input);
    if (!outcome.ok) {
      setStepNotice(outcome.errorMessage ?? "Failed to save provider draft.");
      setTesting(false);
      return;
    }
    const savedId = outcome.result?.provider_config_id ?? providerConfigId;
    setProviderConfigId(savedId);
    setDraftCreated(true);
    const tested = await testProviderConfigConnection(client, savedId);
    setTestResult({ ok: tested.ok, detail: tested.detail });
    setRefreshKey((k) => k + 1);
    setTesting(false);
  }

  async function handleEnableAndFinish(): Promise<void> {
    if (!testResult?.ok) return;
    setEnabling(true);
    setStepNotice(null);
    const enableOutcome = await enableProviderConfig(client, providerConfigId);
    if (!enableOutcome.ok) {
      setStepNotice(
        enableOutcome.errorMessage ?? "Could not enable provider. Re-run Test connection.",
      );
      setEnabling(false);
      return;
    }
    const trimmedGroup = ownerGroup.trim();
    if (trimmedGroup.length > 0) {
      const mapped = await createIdPGroupMapping(client, {
        provider_config_id: providerConfigId,
        external_group: trimmedGroup,
        role_id: "owner",
      });
      if (!mapped) {
        setStepNotice(
          "Provider enabled, but creating the initial owner group mapping failed. You can retry or add it later in Admin -> Identity & Access.",
        );
        setEnabling(false);
        return;
      }
    }
    setEnabling(false);
    await onFinish();
  }

  const controlsDisabled = busy || testing || enabling;

  return (
    <div className="stage">
      <div className="card-head">
        <h2 ref={headingRef} tabIndex={-1}>
          Choose sign-in method
        </h2>
        <p>
          Optional: connect GitHub or Okta now so your team can sign in with SSO immediately, or
          finish with local users only and add providers later.
        </p>
      </div>

      {existingProviders.length > 0 ? (
        <div className="setup-existing-providers" aria-label="Configured providers">
          <p className="section-label">Ready providers</p>
          <ul>
            {existingProviders.map((item) => (
              <li key={item.provider_config_id}>
                <ProviderBrandIcon iconHint={item.brand_preset ?? toFormKind(item.provider_kind)} />
                <span className="setup-provider-name">{deriveProviderLabel(item)}</span>
                <span className="setup-provider-meta">
                  {item.status}
                  {item.managed_by === "environment" ? " · env-managed" : ""}
                </span>
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      <div className="setup-idp-choices" role="radiogroup" aria-label="Sign-in method">
        <button
          type="button"
          role="radio"
          aria-checked={choice === "local"}
          className={`setup-idp-choice${choice === "local" ? " active" : ""}`}
          disabled={controlsDisabled}
          onClick={() => handleSelectChoice("local")}
        >
          <strong>Local users only</strong>
          <span>Finish immediately and manage providers later in Admin.</span>
        </button>
        <button
          type="button"
          role="radio"
          aria-checked={choice === "github"}
          className={`setup-idp-choice${choice === "github" ? " active" : ""}`}
          disabled={controlsDisabled}
          onClick={() => handleSelectChoice("github")}
        >
          <span className="setup-idp-choice-head">
            <ProviderBrandIcon iconHint="github" size={16} />
            <strong>Connect GitHub OAuth</strong>
          </span>
          <span>Sign in with GitHub or GitHub Enterprise Server organizations.</span>
        </button>
        <button
          type="button"
          role="radio"
          aria-checked={choice === "okta"}
          className={`setup-idp-choice${choice === "okta" ? " active" : ""}`}
          disabled={controlsDisabled}
          onClick={() => handleSelectChoice("okta")}
        >
          <span className="setup-idp-choice-head">
            <ProviderBrandIcon iconHint="okta" size={16} />
            <strong>Connect Okta (OIDC or SAML)</strong>
          </span>
          <span>Sign in with Okta via OpenID Connect or SAML 2.0.</span>
        </button>
      </div>

      {choice === "github" ? (
        <SetupGithubFields
          baseUrl={effectiveBaseUrl}
          disabled={controlsDisabled}
          displayLabel={displayLabel}
          clientId={ghClientId}
          clientSecret={ghClientSecret}
          allowedOrgs={ghAllowedOrgs}
          ownerGroup={ownerGroup}
          ghBaseUrl={ghBaseUrl}
          ghApiBaseUrl={ghApiBaseUrl}
          onDisplayLabelChange={(v) => {
            setDisplayLabel(v);
            clearTestResult();
          }}
          onClientIdChange={(v) => {
            setGhClientId(v);
            clearTestResult();
          }}
          onClientSecretChange={(v) => {
            setGhClientSecret(v);
            clearTestResult();
          }}
          onAllowedOrgsChange={(v) => {
            setGhAllowedOrgs(v);
            clearTestResult();
          }}
          onOwnerGroupChange={setOwnerGroup}
          onGhBaseUrlChange={(v) => {
            setGhBaseUrl(v);
            clearTestResult();
          }}
          onGhApiBaseUrlChange={(v) => {
            setGhApiBaseUrl(v);
            clearTestResult();
          }}
        />
      ) : null}

      {choice === "okta" ? (
        <SetupOktaFields
          baseUrl={effectiveBaseUrl}
          providerConfigId={providerConfigId}
          protocol={oktaProtocol}
          disabled={controlsDisabled}
          displayLabel={displayLabel}
          ownerGroup={ownerGroup}
          issuer={oktaIssuer}
          clientId={oktaClientId}
          clientSecret={oktaClientSecret}
          groupClaim={oktaGroupClaim}
          metadataUrl={samlMetadataUrl}
          metadataXml={samlMetadataXml}
          entityId={samlEntityId}
          groupAttribute={samlGroupAttribute}
          spPrivateKey={samlPrivateKey}
          spCertificate={samlCertificate}
          onProtocolChange={handleSelectOktaProtocol}
          onDisplayLabelChange={(v) => {
            setDisplayLabel(v);
            clearTestResult();
          }}
          onOwnerGroupChange={setOwnerGroup}
          onIssuerChange={(v) => {
            setOktaIssuer(v);
            clearTestResult();
          }}
          onClientIdChange={(v) => {
            setOktaClientId(v);
            clearTestResult();
          }}
          onClientSecretChange={(v) => {
            setOktaClientSecret(v);
            clearTestResult();
          }}
          onGroupClaimChange={(v) => {
            setOktaGroupClaim(v);
            clearTestResult();
          }}
          onMetadataUrlChange={(v) => {
            setSamlMetadataUrl(v);
            clearTestResult();
          }}
          onMetadataXmlChange={(v) => {
            setSamlMetadataXml(v);
            clearTestResult();
          }}
          onEntityIdChange={(v) => {
            setSamlEntityId(v);
            clearTestResult();
          }}
          onGroupAttributeChange={(v) => {
            setSamlGroupAttribute(v);
            clearTestResult();
          }}
          onSpPrivateKeyChange={(v) => {
            setSamlPrivateKey(v);
            clearTestResult();
          }}
          onSpCertificateChange={(v) => {
            setSamlCertificate(v);
            clearTestResult();
          }}
        />
      ) : null}

      {testResult ? (
        <div
          className={`alert ${testResult.ok ? "note" : "alert-err"}`}
          role="status"
          aria-live="polite"
        >
          <span>
            {testResult.ok ? "Connection test passed." : "Connection test failed."}
            {testResult.detail ? ` ${testResult.detail}` : ""}
          </span>
        </div>
      ) : null}

      {stepNotice ? (
        <div className="alert alert-err" role="alert">
          <span>{stepNotice}</span>
        </div>
      ) : null}

      {choice !== "local" ? (
        <div className="setup-idp-actions">
          <button
            type="button"
            className="btn-secondary"
            disabled={!formValid() || controlsDisabled}
            onClick={() => void handleTestConnection()}
          >
            {testing ? "Testing…" : "Test connection"}
          </button>
          <button
            type="button"
            className="btn-primary"
            disabled={!testResult?.ok || controlsDisabled}
            onClick={() => void handleEnableAndFinish()}
          >
            {enabling ? "Enabling…" : "Enable & finish setup"}
          </button>
        </div>
      ) : null}
    </div>
  );
}
