// SetupSteps.tsx — step 1 (Claim) and step 2 (Super-user account) presentational
// forms for SetupPage.tsx (#4965, #12776, #12778). Split out to keep
// SetupPage.tsx well under the repository's 500-line file cap.
import { AlertTriangle, ChevronRight } from "lucide-react";
import type { FormEvent } from "react";

export type ProofMode = "generated" | "setup_token";

export interface SetupClaimStepProps {
  readonly explicitClaimMode: boolean;
  readonly proofMode: ProofMode;
  readonly username: string;
  readonly password: string;
  readonly setupToken: string;
  readonly submitting: boolean;
  readonly onProofModeChange: (next: ProofMode) => void;
  readonly onUsernameChange: (value: string) => void;
  readonly onPasswordChange: (value: string) => void;
  readonly onSetupTokenChange: (value: string) => void;
  readonly onSubmit: (e: FormEvent<HTMLFormElement>) => void;
  readonly headingRef: React.RefObject<HTMLHeadingElement | null>;
}

export function SetupClaimStep({
  explicitClaimMode,
  proofMode,
  username,
  password,
  setupToken,
  submitting,
  onProofModeChange,
  onUsernameChange,
  onPasswordChange,
  onSetupTokenChange,
  onSubmit,
  headingRef,
}: SetupClaimStepProps): React.JSX.Element {
  return (
    <div className="stage">
      <div className="card-head">
        <h2 ref={headingRef} tabIndex={-1}>
          Claim this instance
        </h2>
        <p>
          {proofMode === "setup_token"
            ? "This Eshu instance is waiting for first-run setup. Enter the configured setup token to prove you own the deployment."
            : "This Eshu instance hasn't been set up yet. Enter the one-time bootstrap credential to prove you own the deployment."}
        </p>
      </div>
      {!explicitClaimMode ? (
        <div className="seg" role="radiogroup" aria-label="Claim method">
          <button
            type="button"
            role="radio"
            aria-checked={proofMode === "generated"}
            className={proofMode === "generated" ? "active" : ""}
            disabled={submitting}
            onClick={() => onProofModeChange("generated")}
          >
            Bootstrap credential
          </button>
          <button
            type="button"
            role="radio"
            aria-checked={proofMode === "setup_token"}
            className={proofMode === "setup_token" ? "active" : ""}
            disabled={submitting}
            onClick={() => onProofModeChange("setup_token")}
          >
            Setup token
          </button>
        </div>
      ) : null}
      <form id="claim-form" onSubmit={onSubmit}>
        {proofMode === "setup_token" ? (
          <div className="field">
            <label htmlFor="setup-token">Setup token</label>
            <div className="input-shell mono">
              <input
                id="setup-token"
                type="password"
                autoComplete="off"
                value={setupToken}
                disabled={submitting}
                onChange={(e) => onSetupTokenChange(e.target.value)}
                required
              />
            </div>
          </div>
        ) : (
          <>
            <div className="field">
              <label htmlFor="setup-username">Username</label>
              <div className="input-shell">
                <input
                  id="setup-username"
                  type="text"
                  autoComplete="username"
                  value={username}
                  disabled={submitting}
                  onChange={(e) => onUsernameChange(e.target.value)}
                  required
                />
              </div>
            </div>
            <div className="field">
              <label htmlFor="setup-password">One-time password</label>
              <div className="input-shell mono">
                <input
                  id="setup-password"
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  disabled={submitting}
                  onChange={(e) => onPasswordChange(e.target.value)}
                  required
                />
              </div>
            </div>
          </>
        )}
      </form>
      <div className="note">
        <AlertTriangle aria-hidden />
        {proofMode === "setup_token" ? (
          <span>
            Paste the value configured in <code>ESHU_SETUP_TOKEN</code> (or{" "}
            <code>ESHU_SETUP_TOKEN_FILE</code>) for this deployment. It stops working once setup is
            sealed.
          </span>
        ) : (
          <span>
            Retrieve this value on the host where Eshu is running:{" "}
            <code>eshu admin initial-credential</code>. It&apos;s printed once at first boot and
            rotates after a successful claim.
          </span>
        )}
      </div>
    </div>
  );
}

export interface SetupAdminStepProps {
  readonly submitting: boolean;
  readonly username: string;
  readonly newPassword: string;
  readonly confirmPassword: string;
  readonly onUsernameChange: (value: string) => void;
  readonly onNewPasswordChange: (value: string) => void;
  readonly onConfirmPasswordChange: (value: string) => void;
  readonly onSubmit: (e: FormEvent<HTMLFormElement>) => void;
  readonly headingRef: React.RefObject<HTMLHeadingElement | null>;
}

export function SetupAdminStep({
  submitting,
  username,
  newPassword,
  confirmPassword,
  onUsernameChange,
  onNewPasswordChange,
  onConfirmPasswordChange,
  onSubmit,
  headingRef,
}: SetupAdminStepProps): React.JSX.Element {
  const strength = scorePassword(newPassword);
  return (
    <div className="stage">
      <div className="card-head">
        <h2 ref={headingRef} tabIndex={-1}>
          Create the super-user account
        </h2>
        <p>
          This becomes the first owner of the workspace, with full control over members, providers,
          and data sources.
        </p>
      </div>
      <form id="admin-form" onSubmit={onSubmit}>
        <div className="field">
          <label htmlFor="setup-admin-username">Super-user username</label>
          <div className="input-shell">
            <input
              id="setup-admin-username"
              type="text"
              autoComplete="username"
              value={username}
              disabled={submitting}
              onChange={(e) => onUsernameChange(e.target.value)}
              required
            />
          </div>
        </div>
        <div className="field">
          <label htmlFor="setup-new-password">New password</label>
          <div className="input-shell">
            <input
              id="setup-new-password"
              type="password"
              autoComplete="new-password"
              value={newPassword}
              disabled={submitting}
              onChange={(e) => onNewPasswordChange(e.target.value)}
              required
            />
          </div>
          <div className="strength">
            <div className="strength-bars">
              {[0, 1, 2, 3].map((i) => (
                <i
                  key={i}
                  style={{ background: i < strength.score ? strength.color : undefined }}
                />
              ))}
            </div>
            <div className="strength-row">
              <span>Use 12+ characters with a mix of cases, numbers &amp; symbols.</span>
              <b style={{ color: strength.score ? strength.color : undefined }}>{strength.label}</b>
            </div>
          </div>
        </div>
        <div className="field">
          <label htmlFor="setup-confirm-password">Confirm password</label>
          <div className="input-shell">
            <input
              id="setup-confirm-password"
              type="password"
              autoComplete="new-password"
              value={confirmPassword}
              disabled={submitting}
              onChange={(e) => onConfirmPasswordChange(e.target.value)}
              required
            />
          </div>
        </div>
      </form>
      <div className="note">
        <ChevronRight aria-hidden />
        <span>
          A default tenant and workspace are auto-created and assigned to this account. You can
          rename them later in Settings.
        </span>
      </div>
    </div>
  );
}

interface PasswordStrength {
  readonly score: number;
  readonly label: string;
  readonly color: string;
}

function scorePassword(value: string): PasswordStrength {
  let s = 0;
  if (value.length >= 8) s++;
  if (value.length >= 12) s++;
  if (/[a-z]/.test(value) && /[A-Z]/.test(value)) s++;
  if (/\d/.test(value)) s++;
  if (/[^A-Za-z0-9]/.test(value)) s++;
  const score = Math.min(4, Math.max(value ? 1 : 0, s - 1));
  const labels = ["", "Weak", "Fair", "Good", "Strong"];
  const colors = ["", "#f0506e", "#f5b73d", "#2dd4bf", "#2dd4bf"];
  return { score, label: labels[score] ?? "", color: colors[score] ?? "" };
}
