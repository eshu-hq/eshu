// AuthGate.tsx — routes between LoginPage and SetupPage (#4965, #12778).
// Checks GET /api/v0/auth/setup-state first and renders SetupPage while
// needs_setup is true (forwarding claimMode, bootstrapMode, and baseUrl so
// SetupPage avoids a duplicate fetch), falling back to LoginPage on error.
// Also supports resuming SetupPage directly at step 4 (idp) when an owner
// session exists while setup is still unsealed, and switching to LoginPage on
// 409/401/403 recovery so the operator can sign in and finish sealing setup.
// Both LoginPage and SetupPage stay React.lazy to preserve the console bundle
// budget.
import { lazy, Suspense, useState } from "react";

import type { LoginPageProps } from "./LoginPage";
import type { BrowserSessionResponse } from "../api/client";
import { getSetupState } from "../api/setupSession";
import type { SetupStateResponse } from "../api/setupSession";
import { useAsyncResource } from "../hooks/useAsyncResource";

const LoginPage = lazy(() =>
  import("./LoginPage").then((module) => ({ default: module.LoginPage })),
);
const SetupPage = lazy(() =>
  import("./SetupPage").then((module) => ({ default: module.SetupPage })),
);

const DEFAULT_SETUP_LOGIN_NOTICE =
  "Setup credentials were already claimed. Sign in with the super-user account you created to finish sealing setup.";

export interface AuthGateProps extends LoginPageProps {
  readonly pendingSetupSession?: BrowserSessionResponse | null;
}

export function AuthGate({
  pendingSetupSession = null,
  onSuccess,
  ...loginProps
}: AuthGateProps): React.JSX.Element {
  const [trackedPending, setTrackedPending] = useState<BrowserSessionResponse | null>(
    () => pendingSetupSession,
  );
  const [resumeSession, setResumeSession] = useState<BrowserSessionResponse | null>(
    () => pendingSetupSession,
  );
  const [loginNotice, setLoginNotice] = useState<string | null>(null);

  if (pendingSetupSession !== trackedPending) {
    setTrackedPending(pendingSetupSession);
    if (pendingSetupSession) {
      setResumeSession(pendingSetupSession);
      setLoginNotice(null);
    }
  }

  const baseUrlKey = loginProps.baseUrl ?? "";

  // null = still checking; once GET /api/v0/auth/setup-state answers, holds
  // the resolved state. A failed check assumes needs_setup=false (fall back to
  // LoginPage — never surface an unexpected wizard on a transient error).
  // Tag by baseUrl rather than client object identity so a parent re-render
  // constructing a fresh client wrapper for the same backend never unmounts
  // an in-progress setup wizard, while a genuine baseUrl switch resets cleanly.
  const setupRes = useAsyncResource(
    async () => {
      try {
        return { baseUrl: baseUrlKey, state: await getSetupState(loginProps.client) };
      } catch (err: unknown) {
        console.warn("[eshu] GET /api/v0/auth/setup-state failed — falling back to login", err);
        return {
          baseUrl: baseUrlKey,
          state: { needs_setup: false, bootstrap_mode: "" } satisfies SetupStateResponse,
        };
      }
    },
    [loginProps.client, baseUrlKey, Boolean(pendingSetupSession)],
    {
      enabled: !pendingSetupSession,
      initialLoading: !pendingSetupSession,
      fallbackError: "",
    },
  );

  const setupState: SetupStateResponse | null = pendingSetupSession
    ? { needs_setup: true, bootstrap_mode: "" }
    : setupRes.data?.baseUrl === baseUrlKey
      ? setupRes.data.state
      : null;

  function handleSwitchToLogin(reason?: string): void {
    setResumeSession(null);
    setLoginNotice(reason ?? DEFAULT_SETUP_LOGIN_NOTICE);
  }

  function handleLoginSuccess(session: BrowserSessionResponse): void {
    if (setupState?.needs_setup && session.auth.all_scopes === true) {
      setResumeSession(session);
      setLoginNotice(null);
      return;
    }
    onSuccess(session);
  }

  if (setupState === null) {
    return <div className="login-page" aria-busy="true" />;
  }

  const showSetup = setupState.needs_setup && loginNotice === null;
  return (
    <Suspense fallback={<div className="login-page" aria-busy="true" />}>
      {showSetup ? (
        <SetupPage
          client={loginProps.client}
          onSuccess={onSuccess}
          baseUrl={loginProps.baseUrl}
          claimMode={setupState.claim_mode}
          bootstrapMode={setupState.bootstrap_mode}
          initialStep={resumeSession ? "idp" : "claim"}
          initialSession={resumeSession}
          onSwitchToLogin={handleSwitchToLogin}
        />
      ) : (
        <LoginPage
          {...loginProps}
          onSuccess={handleLoginSuccess}
          notice={loginNotice ?? loginProps.notice}
        />
      )}
    </Suspense>
  );
}
