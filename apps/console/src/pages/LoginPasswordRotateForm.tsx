// LoginPasswordRotateForm.tsx — inline forced password rotation step for
// LoginPage.tsx when POST /api/v0/auth/local/login answers HTTP 202 with
// { status: "must_change_password" } (#12778).
import { Info, Lock } from "lucide-react";
import type { FormEvent } from "react";

export const MIN_NEW_PASSWORD_LENGTH = 12;

export interface LoginPasswordRotateFormProps {
  readonly newPassword: string;
  readonly confirmPassword: string;
  readonly mfaCode: string;
  readonly showMfaField: boolean;
  readonly submitting: boolean;
  readonly onNewPasswordChange: (value: string) => void;
  readonly onConfirmPasswordChange: (value: string) => void;
  readonly onMfaCodeChange: (value: string) => void;
  readonly onSubmit: (e: FormEvent<HTMLFormElement>) => void;
  readonly onBack: () => void;
}

export function LoginPasswordRotateForm({
  newPassword,
  confirmPassword,
  mfaCode,
  showMfaField,
  submitting,
  onNewPasswordChange,
  onConfirmPasswordChange,
  onMfaCodeChange,
  onSubmit,
  onBack,
}: LoginPasswordRotateFormProps): React.JSX.Element {
  return (
    <form onSubmit={onSubmit}>
      <div className="note">
        <Info aria-hidden />
        <span>
          Your password must be changed before signing in. Choose a new password of at least{" "}
          {MIN_NEW_PASSWORD_LENGTH} characters.
        </span>
      </div>
      <div className="field">
        <label htmlFor="login-new-password">New password</label>
        <div className="input-shell lead-icon">
          <span className="input-lead" aria-hidden>
            <Lock />
          </span>
          <input
            id="login-new-password"
            type="password"
            autoComplete="new-password"
            value={newPassword}
            disabled={submitting}
            onChange={(e) => onNewPasswordChange(e.target.value)}
            required
          />
        </div>
      </div>
      <div className="field">
        <label htmlFor="login-confirm-password">Confirm new password</label>
        <div className="input-shell lead-icon">
          <span className="input-lead" aria-hidden>
            <Lock />
          </span>
          <input
            id="login-confirm-password"
            type="password"
            autoComplete="new-password"
            value={confirmPassword}
            disabled={submitting}
            onChange={(e) => onConfirmPasswordChange(e.target.value)}
            required
          />
        </div>
      </div>
      {showMfaField ? (
        <div className="field">
          <label htmlFor="login-rotate-mfa">Authenticator code or recovery code</label>
          <div className="input-shell">
            <input
              id="login-rotate-mfa"
              type="text"
              autoComplete="one-time-code"
              placeholder="6-digit code or recovery code"
              value={mfaCode}
              disabled={submitting}
              onChange={(e) => onMfaCodeChange(e.target.value)}
            />
          </div>
        </div>
      ) : null}
      <button
        className="btn-primary btn-block"
        type="submit"
        disabled={submitting}
        data-loading={submitting ? "true" : undefined}
      >
        <span className="spin" aria-hidden />
        <span className="btn-label">
          {submitting ? "Updating password…" : "Update password and sign in"}
        </span>
      </button>
      <button
        className="btn-secondary btn-block"
        type="button"
        disabled={submitting}
        onClick={onBack}
      >
        Back to sign in
      </button>
    </form>
  );
}
