// SetupPage.tsx — 4-step first-run setup wizard (#4965, #12776, #12778):
//   1. Claim: prove ownership via ESHU_SETUP_TOKEN[_FILE] or one-time generated credential
//   2. Super-user: choose super-user username (default "admin") and 12+ char password
//   3. Secure: issue authenticated owner session (defer_seal=true), enroll optional
//      TOTP QR authenticator app, and save 10 one-time recovery codes
//   4. Sign-in: optionally configure GitHub OAuth or Okta (OIDC/SAML) + owner group
//      mapping, then permanently seal setup via POST /api/v0/auth/setup/complete
import { AlertTriangle, ChevronRight } from "lucide-react";
import { useEffect, useRef, useState, type FormEvent } from "react";

import { AuthBrandMark } from "./AuthBrandMark";
import { SetupIdPStep } from "./SetupIdPStep";
import type { SetupIdPChoice } from "./SetupIdPStep";
import { SetupMFAStep } from "./SetupMFAStep";
import { SetupAdminStep, SetupClaimStep } from "./SetupSteps";
import type { ProofMode } from "./SetupSteps";
import { loadCurrentSession } from "../api/authSession";
import type { BrowserSessionResponse, EshuApiClient } from "../api/client";
import { claimSetup, completeSetup, completeSetupMFA, createSetupAdmin } from "../api/setupSession";
import type { SetupProof } from "../api/setupSession";
import "./authFlow.css";

export interface SetupPageProps {
  readonly client: EshuApiClient;
  readonly onSuccess: (session: BrowserSessionResponse) => void;
  readonly baseUrl?: string;
  readonly claimMode?: string;
  readonly bootstrapMode?: string;
  readonly initialStep?: "claim" | "idp";
  readonly initialSession?: BrowserSessionResponse | null;
  readonly onSwitchToLogin?: (reason?: string) => void;
}

type SetupStep = "claim" | "admin" | "mfa" | "idp";

const MIN_SETUP_PASSWORD_LENGTH = 12;

const STEPS: ReadonlyArray<{ id: SetupStep; k: string; t: string }> = [
  { id: "claim", k: "Step 1", t: "Claim" },
  { id: "admin", k: "Step 2", t: "Super-user" },
  { id: "mfa", k: "Step 3", t: "Secure" },
  { id: "idp", k: "Step 4", t: "Sign-in" },
];

export function SetupPage({
  client,
  onSuccess,
  baseUrl = "",
  claimMode,
  initialStep,
  initialSession = null,
  onSwitchToLogin,
}: SetupPageProps): React.JSX.Element {
  const explicitClaimMode = claimMode === "setup_token" || claimMode === "generated_credential";
  const resumeAtIdp = initialStep === "idp" && initialSession !== null;
  const [step, setStep] = useState<SetupStep>(resumeAtIdp ? "idp" : "claim");
  const [proofMode, setProofMode] = useState<ProofMode>(
    claimMode === "setup_token" ? "setup_token" : "generated",
  );
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [setupToken, setSetupToken] = useState("");
  const [adminUsername, setAdminUsername] = useState("admin");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [codes, setCodes] = useState<readonly string[] | null>(null);
  const [session, setSession] = useState<BrowserSessionResponse | null>(initialSession);
  const [saved, setSaved] = useState(false);
  const [idpChoice, setIdpChoice] = useState<SetupIdPChoice>("local");
  const [mfaFailed, setMfaFailed] = useState(false);
  const [mfaAttempt, setMfaAttempt] = useState(0);
  const [needsRelogin, setNeedsRelogin] = useState(false);
  const mfaRequested = useRef(false);
  const headingRef = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    headingRef.current?.focus();
  }, [step]);

  function currentProof(): SetupProof {
    if (proofMode === "setup_token") {
      return { mode: "setup_token", setupToken: setupToken.trim() };
    }
    return { mode: "generated", username: username.trim(), password };
  }

  function invalidProofMessage(): string {
    return proofMode === "setup_token" ? WRONG_SETUP_TOKEN_MESSAGE : WRONG_CREDENTIAL_MESSAGE;
  }

  async function handleFinalizedConflict(): Promise<void> {
    try {
      const existing = await loadCurrentSession(client);
      if (existing !== null && existing.auth.all_scopes === true) {
        setSession(existing);
        setErrorMsg(null);
        setNeedsRelogin(false);
        setStep("idp");
        return;
      }
    } catch {
      // Session probe failed; fall through to login recovery or inline message.
    }
    if (onSwitchToLogin) {
      onSwitchToLogin(SETUP_CLAIMED_LOGIN_NOTICE);
      return;
    }
    setErrorMsg(SETUP_FINALIZED_MESSAGE);
  }

  async function handleClaimSubmit(e: FormEvent<HTMLFormElement>): Promise<void> {
    e.preventDefault();
    setSubmitting(true);
    setErrorMsg(null);
    setNeedsRelogin(false);
    const proof = currentProof();
    try {
      const result = await claimSetup(client, proof);
      switch (result.status) {
        case "claimed":
          setAdminUsername(proof.mode === "generated" && proof.username ? proof.username : "admin");
          setStep("admin");
          break;
        case "invalid":
          setErrorMsg(invalidProofMessage());
          break;
        case "conflict":
          await handleFinalizedConflict();
          break;
        case "gone":
          setErrorMsg(SETUP_UNAVAILABLE_MESSAGE);
          break;
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Failed to verify setup claim.");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleAdminSubmit(e: FormEvent<HTMLFormElement>): Promise<void> {
    e.preventDefault();
    if (newPassword.length < MIN_SETUP_PASSWORD_LENGTH) {
      setErrorMsg(`New password must be at least ${MIN_SETUP_PASSWORD_LENGTH} characters.`);
      return;
    }
    if (newPassword !== confirmPassword) {
      setErrorMsg("New password and confirmation do not match.");
      return;
    }
    setSubmitting(true);
    setErrorMsg(null);
    setNeedsRelogin(false);
    try {
      const result = await createSetupAdmin(client, {
        proof: currentProof(),
        newUsername: adminUsername.trim(),
        newPassword,
      });
      switch (result.status) {
        case "admin_created":
          setStep("mfa");
          break;
        case "username_conflict":
          setErrorMsg("That username is already in use. Choose a different super-user username.");
          break;
        case "validation_error":
          setErrorMsg(result.message);
          break;
        case "invalid":
          setErrorMsg(invalidProofMessage());
          setStep("claim");
          break;
        case "conflict":
          await handleFinalizedConflict();
          break;
        case "gone":
          setErrorMsg(SETUP_UNAVAILABLE_MESSAGE);
          break;
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Failed to create super-user account.");
    } finally {
      setSubmitting(false);
    }
  }

  // Entering step 3 issues the authenticated owner session with defer_seal=true
  // and generates the one-time recovery codes. Guarded by mfaRequested so React
  // StrictMode double-invoke or navigating back from step 4 cannot double-POST.
  useEffect(() => {
    if (step !== "mfa" || mfaRequested.current) return;
    mfaRequested.current = true;
    setSubmitting(true);
    setErrorMsg(null);
    setMfaFailed(false);
    setNeedsRelogin(false);
    void (async () => {
      try {
        const result = await completeSetupMFA(client, { proof: currentProof(), deferSeal: true });
        switch (result.status) {
          case "completed":
          case "mfa_enrolled":
            setCodes(result.recoveryCodes);
            setSession(result.session);
            break;
          case "invalid":
            setMfaFailed(true);
            setErrorMsg(invalidProofMessage());
            break;
          case "conflict":
            await handleFinalizedConflict();
            break;
          case "gone":
            setMfaFailed(true);
            setErrorMsg(SETUP_UNAVAILABLE_MESSAGE);
            break;
        }
      } catch (err: unknown) {
        setMfaFailed(true);
        setErrorMsg(err instanceof Error ? err.message : "Failed to generate recovery codes.");
      } finally {
        setSubmitting(false);
      }
    })();
    // Intentionally keyed only on step and mfaAttempt: one-shot MFA enrollment
    // runs on entering step "mfa" or clicking Retry, and client/proof/callback
    // identity changes must not trigger a second POST /api/v0/auth/setup/mfa.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [step, mfaAttempt]);

  function handleRetryMFA(): void {
    mfaRequested.current = false;
    setMfaFailed(false);
    setErrorMsg(null);
    setMfaAttempt((n) => n + 1);
  }

  async function handleSealAndFinish(): Promise<void> {
    if (!session) return;
    setSubmitting(true);
    setErrorMsg(null);
    setNeedsRelogin(false);
    try {
      const result = await completeSetup(client);
      switch (result.status) {
        case "sealed":
        case "conflict":
        case "gone":
          onSuccess(session);
          break;
        case "unauthorized":
        case "forbidden":
          setNeedsRelogin(true);
          setErrorMsg(
            "Your session could not seal setup. Sign in with your new super-user account to complete setup.",
          );
          break;
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Failed to finalize setup.");
    } finally {
      setSubmitting(false);
    }
  }

  const stepIndex = STEPS.findIndex((s) => s.id === step);
  const backDisabled = step === "claim" || step === "mfa" || (step === "idp" && codes === null);
  const mfaContinueDisabled = !saved || codes === null || submitting;

  return (
    <div className="login-page">
      <div className="auth-brand">
        <AuthBrandMark size={38} />
        <span className="auth-brand-name">
          e<b>shu</b>
        </span>
      </div>

      <section className="login-card setup-card" aria-label="First-run setup">
        <ol className="stepper" aria-label="Setup progress">
          {STEPS.map((s, i) => (
            <li
              key={s.id}
              style={{ display: "contents" }}
              aria-current={i === stepIndex ? "step" : undefined}
            >
              {i > 0 ? (
                <span className={`step-line${i <= stepIndex ? " fill" : ""}`} aria-hidden />
              ) : null}
              <div
                className="step"
                data-state={i < stepIndex ? "done" : i === stepIndex ? "active" : "upcoming"}
              >
                <span className="step-dot" aria-hidden>
                  {i < stepIndex ? <ChevronRight size={15} /> : i + 1}
                </span>
                <span className="step-txt">
                  <span className="step-k">{s.k}</span>
                  <span className="step-t">{s.t}</span>
                </span>
              </div>
            </li>
          ))}
        </ol>

        <div className="card-body">
          {errorMsg !== null ? (
            <div className="alert alert-err" role="alert" aria-live="assertive">
              <AlertTriangle aria-hidden />
              <div className="alert-body">
                <span>{errorMsg}</span>
                {needsRelogin && onSwitchToLogin ? (
                  <button
                    type="button"
                    className="btn-mini"
                    onClick={() => onSwitchToLogin(SETUP_RELOGIN_NOTICE)}
                  >
                    Sign in to finish setup
                  </button>
                ) : null}
              </div>
            </div>
          ) : null}

          {step === "claim" ? (
            <SetupClaimStep
              explicitClaimMode={explicitClaimMode}
              proofMode={proofMode}
              username={username}
              password={password}
              setupToken={setupToken}
              submitting={submitting}
              onProofModeChange={(next) => {
                setProofMode(next);
                setErrorMsg(null);
              }}
              onUsernameChange={setUsername}
              onPasswordChange={setPassword}
              onSetupTokenChange={setSetupToken}
              onSubmit={(e) => {
                void handleClaimSubmit(e);
              }}
              headingRef={headingRef}
            />
          ) : null}

          {step === "admin" ? (
            <SetupAdminStep
              submitting={submitting}
              username={adminUsername}
              newPassword={newPassword}
              confirmPassword={confirmPassword}
              onUsernameChange={setAdminUsername}
              onNewPasswordChange={setNewPassword}
              onConfirmPasswordChange={setConfirmPassword}
              onSubmit={(e) => {
                void handleAdminSubmit(e);
              }}
              headingRef={headingRef}
            />
          ) : null}

          {step === "mfa" ? (
            <SetupMFAStep
              client={client}
              codes={codes}
              session={session}
              saved={saved}
              failed={mfaFailed}
              retrying={submitting}
              onRetry={handleRetryMFA}
              onSavedChange={setSaved}
              headingRef={headingRef}
            />
          ) : null}

          {step === "idp" ? (
            <SetupIdPStep
              client={client}
              baseUrl={baseUrl}
              choice={idpChoice}
              busy={submitting}
              onChoiceChange={setIdpChoice}
              onFinish={handleSealAndFinish}
              headingRef={headingRef}
            />
          ) : null}
        </div>

        <div className="card-foot">
          <span className="step-count">
            Step {stepIndex + 1} of {STEPS.length}
          </span>
          <div className="foot-btns">
            <button
              type="button"
              className="btn-ghost"
              disabled={backDisabled || submitting}
              onClick={() => setStep(step === "idp" ? "mfa" : "claim")}
            >
              Back
            </button>
            {step === "claim" || step === "admin" ? (
              <button
                type="submit"
                form={step === "claim" ? "claim-form" : "admin-form"}
                className="btn-primary"
                disabled={submitting}
                data-loading={submitting ? "true" : undefined}
              >
                <span className="spin" aria-hidden />
                <span className="btn-label">Continue</span>
                <ChevronRight aria-hidden size={16} />
              </button>
            ) : step === "mfa" ? (
              <button
                type="button"
                className="btn-primary"
                disabled={mfaContinueDisabled}
                onClick={() => setStep("idp")}
              >
                <span className="btn-label">Continue</span>
                <ChevronRight aria-hidden size={16} />
              </button>
            ) : idpChoice === "local" ? (
              <button
                type="button"
                className="btn-primary"
                disabled={submitting}
                data-loading={submitting ? "true" : undefined}
                onClick={() => {
                  void handleSealAndFinish();
                }}
              >
                <span className="spin" aria-hidden />
                <span className="btn-label">{submitting ? "Finishing…" : "Finish setup"}</span>
              </button>
            ) : (
              <button
                type="button"
                className="btn-ghost"
                disabled={submitting}
                onClick={() => {
                  void handleSealAndFinish();
                }}
              >
                Skip — finish with local users
              </button>
            )}
          </div>
        </div>
      </section>
    </div>
  );
}

const WRONG_CREDENTIAL_MESSAGE =
  "That credential is wrong or expired. Retrieve it again with `eshu admin initial-credential`, " +
  "or regenerate it with `eshu admin reset-initial-credential`.";

const WRONG_SETUP_TOKEN_MESSAGE =
  "That setup token is invalid. Verify `ESHU_SETUP_TOKEN` (or `ESHU_SETUP_TOKEN_FILE`) on this deployment and try again.";

const SETUP_FINALIZED_MESSAGE =
  "Setup credentials were already finalized. Complete setup via your active owner session or sign in instead.";

const SETUP_CLAIMED_LOGIN_NOTICE =
  "Setup credentials were already claimed. Sign in with the super-user account you created to finish sealing setup.";

const SETUP_RELOGIN_NOTICE =
  "Your setup session expired. Sign in with the super-user account you created to finish sealing setup.";

const SETUP_UNAVAILABLE_MESSAGE =
  "Setup is no longer available — this instance already has an administrator. Sign in instead.";
