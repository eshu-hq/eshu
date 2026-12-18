// pages/ProfilePasswordControl.tsx — self-service local password rotation
// control for ProfilePage.tsx. Calls POST /api/v0/auth/local/password/rotate
// via rotateLocalPassword() so any signed-in local user (including the
// bootstrap admin) can voluntarily set a permanent password at any time.
// Never logs or renders submitted passwords.
import { useState, type FormEvent } from "react";

import { MIN_NEW_PASSWORD_LENGTH } from "./LoginPasswordRotateForm";
import { rotateLocalPassword } from "../api/authSession";
import type { EshuApiClient } from "../api/client";

export interface ProfilePasswordControlProps {
  readonly client: EshuApiClient;
  readonly hasActiveMfa: boolean;
  readonly onChanged: () => void;
}

export function ProfilePasswordControl({
  client,
  hasActiveMfa,
  onChanged,
}: ProfilePasswordControlProps): React.JSX.Element {
  const [openForClient, setOpenForClient] = useState<EshuApiClient | null>(null);
  const [login, setLogin] = useState("");
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [mfaCode, setMfaCode] = useState("");
  const [mfaPrompted, setMfaPrompted] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [successForClient, setSuccessForClient] = useState<{
    readonly client: EshuApiClient;
    readonly message: string;
  } | null>(null);

  const open = openForClient === client;
  const success =
    successForClient && successForClient.client === client ? successForClient.message : null;
  const showMfaField = hasActiveMfa || mfaPrompted;

  function resetFields(): void {
    setLogin("");
    setCurrentPassword("");
    setNewPassword("");
    setConfirmPassword("");
    setMfaCode("");
    setMfaPrompted(false);
    setError(null);
  }

  function handleOpen(): void {
    resetFields();
    setSuccessForClient(null);
    setOpenForClient(client);
  }

  function handleCancel(): void {
    resetFields();
    setOpenForClient(null);
  }

  async function handleSubmit(e: FormEvent<HTMLFormElement>): Promise<void> {
    e.preventDefault();
    const trimmedLogin = login.trim();
    if (trimmedLogin.length === 0) {
      setError("Enter your username.");
      return;
    }
    if (currentPassword.length === 0) {
      setError("Enter your current password.");
      return;
    }
    if (newPassword.length < MIN_NEW_PASSWORD_LENGTH) {
      setError(`New password must be at least ${MIN_NEW_PASSWORD_LENGTH} characters.`);
      return;
    }
    if (newPassword !== confirmPassword) {
      setError("New password and confirmation do not match.");
      return;
    }

    setBusy(true);
    setError(null);
    setSuccessForClient(null);
    try {
      const result = await rotateLocalPassword(client, {
        login: trimmedLogin,
        currentPassword,
        newPassword,
        mfaCode: mfaCode.trim() || undefined,
      });
      switch (result.status) {
        case "ok":
          resetFields();
          setOpenForClient(null);
          setSuccessForClient({
            client,
            message: "Password updated. Use your new password the next time you sign in.",
          });
          onChanged();
          break;
        case "mfa_required":
          setMfaPrompted(true);
          setError(
            "Enter your authenticator app code or a recovery code to finish changing your password.",
          );
          break;
        case "invalid_password":
          setError(result.message ?? "New password does not meet policy requirements.");
          break;
        case "locked":
          setError(
            result.lockedUntil
              ? `Account locked until ${new Date(result.lockedUntil).toLocaleString()}.`
              : "Account is temporarily locked. Try again later.",
          );
          break;
        case "disabled":
          setError("Account disabled — contact an admin.");
          break;
        case "invalid":
          setError(
            "Could not update password — check your username, current password, and MFA code.",
          );
          break;
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update password.");
    } finally {
      setBusy(false);
    }
  }

  if (!open) {
    return (
      <div className="profile-password-control">
        {success ? (
          <p className="profile-password-success" role="status">
            {success}
          </p>
        ) : null}
        <button type="button" className="btn-ghost" onClick={handleOpen}>
          Change password
        </button>
      </div>
    );
  }

  return (
    <div className="profile-password-control">
      <form
        className="profile-password-form"
        aria-label="Change password"
        onSubmit={(e) => void handleSubmit(e)}
      >
        <label className="provider-field">
          <span>Username</span>
          <input
            type="text"
            autoComplete="username"
            placeholder="e.g. admin"
            value={login}
            disabled={busy}
            onChange={(e) => setLogin(e.target.value)}
          />
          <small>Enter the username you sign in with (for example, admin).</small>
        </label>
        <label className="provider-field">
          <span>Current password</span>
          <input
            type="password"
            autoComplete="current-password"
            value={currentPassword}
            disabled={busy}
            onChange={(e) => setCurrentPassword(e.target.value)}
          />
        </label>
        <label className="provider-field">
          <span>New password</span>
          <input
            type="password"
            autoComplete="new-password"
            placeholder={`At least ${MIN_NEW_PASSWORD_LENGTH} characters`}
            value={newPassword}
            disabled={busy}
            onChange={(e) => setNewPassword(e.target.value)}
          />
        </label>
        <label className="provider-field">
          <span>Confirm new password</span>
          <input
            type="password"
            autoComplete="new-password"
            value={confirmPassword}
            disabled={busy}
            onChange={(e) => setConfirmPassword(e.target.value)}
          />
        </label>
        {showMfaField ? (
          <label className="provider-field">
            <span>Authenticator code or recovery code</span>
            <input
              type="text"
              autoComplete="one-time-code"
              placeholder="6-digit code or recovery code"
              value={mfaCode}
              disabled={busy}
              onChange={(e) => setMfaCode(e.target.value)}
            />
          </label>
        ) : null}
        {error ? (
          <p className="admin-password-reset-error" role="alert">
            {error}
          </p>
        ) : null}
        <div className="profile-password-actions">
          <button type="submit" className="btn-ghost" disabled={busy}>
            {busy ? "Updating…" : "Update password"}
          </button>
          <button type="button" className="btn-ghost" disabled={busy} onClick={handleCancel}>
            Cancel
          </button>
        </div>
      </form>
    </div>
  );
}
