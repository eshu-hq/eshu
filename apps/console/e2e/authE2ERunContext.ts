// authE2ERunContext.ts — the shared, read-only inputs every extracted auth E2E
// step module receives from runAuthE2E.ts, so the runner itself stays a thin
// orchestrator under the repository's 500-line cap.
import type { Browser } from "playwright";

import type { AdminCliConfig } from "./authE2EAdminCli.ts";
import type { DeclarativeFile } from "./authE2EDeclarative.ts";
import type { AuthE2EStep } from "./authE2EStepRecorder.ts";

export interface AuthE2ERunContext {
  readonly step: AuthE2EStep;
  readonly browser: Browser;
  readonly baseUrl: string;
  readonly apiBase: string;
  readonly navTimeoutMs: number;
  readonly screenshotsDir: string;
  readonly repoRoot: string;
  readonly repoGoDir: string;
  readonly composeProject: string;
  // cli carries the exact-source eshu binary, stack DSN and data-encryption key.
  readonly cli: AdminCliConfig;
  // setupToken is the stack's ESHU_SETUP_TOKEN value (ESHU_E2E_SETUP_TOKEN); it
  // is only read when the stack advertises claim_mode=setup_token.
  readonly setupToken: string;
  // declaredFile is the parsed ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE document the
  // stack booted with (ESHU_E2E_DECLARATIVE_FILE), or null for local-user mode.
  readonly declaredFile: DeclarativeFile | null;
  // declaredLiveOidc opts into a live OIDC login round trip against the declared
  // OIDC provider (ESHU_E2E_DECLARATIVE_LIVE_OIDC=true); requires a stack whose
  // declared issuer resolves to a live TLS IdP rather than idp.example.test.
  readonly declaredLiveOidc: boolean;
}
