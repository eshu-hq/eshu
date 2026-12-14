// AuthGate.tsx — routes between LoginPage and SetupPage (#4965, #12778).
// Checks GET /api/v0/auth/setup-state first and renders SetupPage while
// needs_setup is true (forwarding claimMode, bootstrapMode, and baseUrl so
// SetupPage avoids a duplicate fetch), falling back to LoginPage on error.
// Both LoginPage and SetupPage stay React.lazy to preserve the console bundle
// budget.
import { lazy, Suspense, useEffect, useState } from "react";

import type { LoginPageProps } from "./LoginPage";
import { getSetupState } from "../api/setupSession";
import type { SetupStateResponse } from "../api/setupSession";

const LoginPage = lazy(() =>
  import("./LoginPage").then((module) => ({ default: module.LoginPage })),
);
const SetupPage = lazy(() =>
  import("./SetupPage").then((module) => ({ default: module.SetupPage })),
);

export type AuthGateProps = LoginPageProps;

export function AuthGate(props: AuthGateProps): React.JSX.Element {
  // null = still checking; once GET /api/v0/auth/setup-state answers, holds
  // the resolved state. A failed check assumes needs_setup=false (fall back to
  // LoginPage — never surface an unexpected wizard on a transient error).
  const [setupState, setSetupState] = useState<SetupStateResponse | null>(null);

  useEffect(() => {
    let cancelled = false;
    getSetupState(props.client)
      .then((state) => {
        if (!cancelled) setSetupState(state);
      })
      .catch((err: unknown) => {
        console.warn("[eshu] GET /api/v0/auth/setup-state failed — falling back to login", err);
        if (!cancelled) setSetupState({ needs_setup: false, bootstrap_mode: "" });
      });
    return () => {
      cancelled = true;
    };
  }, [props.client]);

  if (setupState === null) {
    return <div className="login-page" aria-busy="true" />;
  }
  return (
    <Suspense fallback={<div className="login-page" aria-busy="true" />}>
      {setupState.needs_setup ? (
        <SetupPage
          client={props.client}
          onSuccess={props.onSuccess}
          baseUrl={props.baseUrl}
          claimMode={setupState.claim_mode}
          bootstrapMode={setupState.bootstrap_mode}
        />
      ) : (
        <LoginPage {...props} />
      )}
    </Suspense>
  );
}
