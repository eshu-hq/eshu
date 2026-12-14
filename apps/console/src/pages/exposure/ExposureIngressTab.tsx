// pages/exposure/ExposureIngressTab.tsx
// Tab 1 (Service Ingress Path): zero-useEffect implementation of the
// entrypoint-first exposure surface (#3403, #12795). Uses useAsyncResource for
// AbortSignal cancellation, StrictMode safety, and boot-race recovery, plus
// render-time URL sync for external history invalidation.

import { useMemo, useRef, useState, type FormEvent } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  loadExposureIngress,
  type ExposureIngress,
  type IngressHop,
} from "../../api/exposureIngress";
import {
  exposureServiceOptions,
  resolveExposureServiceSelection,
  type ExposureServiceSelectionResult,
} from "../../api/exposureServiceSelection";
import type { ServiceRow } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { ExposureIngressView, NoExposureChainNotice } from "../ExposureIngressView";
import { ExposurePathAdvanced } from "../ExposurePathAdvanced";
import { ExposureServiceSelector } from "../ExposureServiceSelector";

interface IngressRequest {
  readonly nonce: number;
  readonly query: string;
}

type IngressOutcome =
  | {
      readonly canonicalId: string;
      readonly displayName: string;
      readonly ingress: ExposureIngress;
      readonly kind: "resolved";
      readonly nonce: number;
    }
  | {
      readonly kind: "selection_error";
      readonly message: string;
      readonly nonce: number;
    };

export interface ExposureIngressTabProps {
  readonly catalogTruncated?: boolean;
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly services?: readonly ServiceRow[];
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

export function ExposureIngressTab({
  catalogTruncated = false,
  client,
  searchParams,
  services = [],
  setSearchParams,
}: ExposureIngressTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const options = useMemo(() => exposureServiceOptions(services), [services]);
  const urlService = (searchParams.get("service") ?? "").trim();

  const nonceRef = useRef(urlService.length > 0 ? 1 : 0);
  const pendingSelfUrlRef = useRef<string | null>(null);
  const [prevUrlService, setPrevUrlService] = useState(urlService);
  const [service, setService] = useState(urlService);
  const [selectedCanonical, setSelectedCanonical] = useState("");
  const [request, setRequest] = useState<IngressRequest | null>(() =>
    urlService.length > 0 ? { nonce: 1, query: urlService } : null,
  );
  const [validationError, setValidationError] = useState("");
  const [selectedChain, setSelectedChain] = useState(0);
  const [selectedHop, setSelectedHop] = useState<IngressHop | null>(null);
  const [advancedOpen, setAdvancedOpen] = useState(false);

  // Sync external URL history changes (?service= removed or replaced) during
  // render so stale ingress truth clears immediately even while disconnected.
  // Self-initiated URL updates (after resolving a name or clearing on edit)
  // are skipped via pendingSelfUrlRef so they never re-trigger a fetch.
  if (prevUrlService !== urlService) {
    setPrevUrlService(urlService);
    if (pendingSelfUrlRef.current === urlService) {
      pendingSelfUrlRef.current = null;
    } else {
      pendingSelfUrlRef.current = null;
      setSelectedCanonical("");
      setValidationError("");
      setSelectedChain(0);
      setSelectedHop(null);
      if (urlService.length === 0) {
        setService("");
        setRequest(null);
      } else {
        nonceRef.current += 1;
        setService(urlService);
        setRequest({ nonce: nonceRef.current, query: urlService });
      }
    }
  }

  const resource = useAsyncResource<IngressOutcome>(
    async (signal) => {
      if (!client || request === null) {
        return { kind: "selection_error", message: "", nonce: request?.nonce ?? 0 };
      }
      const resolution = await resolveExposureServiceSelection({
        client,
        options,
        query: request.query,
        signal,
      });
      if (resolution.status !== "resolved") {
        return {
          kind: "selection_error",
          message: selectionError(resolution),
          nonce: request.nonce,
        };
      }
      const canonicalId = resolution.option.canonicalId;
      const loaded = await loadExposureIngress(client, canonicalId, signal);
      return {
        canonicalId,
        displayName: resolution.option.displayName,
        ingress: loaded,
        kind: "resolved",
        nonce: request.nonce,
      };
    },
    [client, request?.query ?? "", request?.nonce ?? 0],
    {
      enabled: canLoad && request !== null && request.query.trim().length > 0,
      fallbackError: "Service resolution or ingress tracing is unavailable.",
      onSuccess: (outcome) => {
        if (outcome.kind !== "resolved") return;
        setSelectedCanonical(outcome.canonicalId);
        setService(outcome.displayName);
        if ((searchParams.get("service") ?? "").trim() !== outcome.canonicalId) {
          pendingSelfUrlRef.current = outcome.canonicalId;
          const next = new URLSearchParams(searchParams);
          next.set("service", outcome.canonicalId);
          setSearchParams(next, { replace: true });
        }
      },
      resetDataOnReload: true,
    },
  );

  const clearDeepLink = (): void => {
    if (!searchParams.has("service")) return;
    pendingSelfUrlRef.current = "";
    const next = new URLSearchParams(searchParams);
    next.delete("service");
    setSearchParams(next, { replace: true });
  };

  const invalidateActiveRequest = (): void => {
    setRequest(null);
    setValidationError("");
    setSelectedChain(0);
    setSelectedHop(null);
  };

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const trimmed = service.trim();
    if (trimmed.length === 0) {
      setValidationError("Choose an authorized service or paste a canonical workload:… handle.");
      return;
    }
    setValidationError("");
    setSelectedChain(0);
    setSelectedHop(null);
    nonceRef.current += 1;
    setRequest({ nonce: nonceRef.current, query: selectedCanonical || trimmed });
  }

  const activeOutcome =
    canLoad && request !== null && resource.data !== null && resource.data.nonce === request.nonce
      ? resource.data
      : null;

  const busy =
    canLoad &&
    request !== null &&
    (resource.loading || (activeOutcome === null && resource.error === null));

  const ingress = activeOutcome?.kind === "resolved" ? activeOutcome.ingress : null;
  const error =
    validationError ||
    (activeOutcome?.kind === "selection_error" ? activeOutcome.message : "") ||
    (ingress?.provenance === "unavailable"
      ? (ingress.error ?? "Service resolution or ingress tracing is unavailable.")
      : "") ||
    (canLoad && request !== null && resource.error ? resource.error : "");

  const chains = ingress?.chains ?? [];
  const active = chains[selectedChain] ?? chains[0];

  return (
    <div className="exposure-tab-body" data-testid="exposure-ingress-tab">
      <form className="exposure-entry-form" onSubmit={submit}>
        <ExposureServiceSelector
          busy={busy}
          catalogTruncated={catalogTruncated}
          onChoose={(option) => {
            invalidateActiveRequest();
            clearDeepLink();
            setSelectedCanonical(option.canonicalId);
            setService(option.displayName);
          }}
          onValueChange={(value) => {
            invalidateActiveRequest();
            clearDeepLink();
            setSelectedCanonical("");
            setService(value);
          }}
          options={options}
          value={service}
        />
        <button className="btn-ghost active" disabled={!canLoad || busy} type="submit">
          {busy ? "Resolving…" : "Trace ingress"}
        </button>
      </form>

      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}
      {error ? (
        <p className="src-err" role="alert">
          {error}
        </p>
      ) : null}

      {busy ? (
        <div className="conn-state compact mt">
          <div aria-hidden className="conn-spinner" />
          <p>Resolving service and tracing ingress chain…</p>
        </div>
      ) : ingress !== null && ingress.provenance === "live" ? (
        <ExposureIngressView
          active={active}
          ingress={ingress}
          onSelectChain={(index) => {
            setSelectedChain(index);
            setSelectedHop(null);
          }}
          onSelectHop={setSelectedHop}
          selectedChain={selectedChain}
          selectedHop={selectedHop}
        />
      ) : ingress !== null && ingress.provenance === "empty" && !error ? (
        <NoExposureChainNotice ingress={ingress} />
      ) : ingress === null && !error ? (
        <p className="empty mt">Enter an internet-facing service to trace its ingress chain.</p>
      ) : null}

      <details
        className="exposure-advanced-disclosure"
        onToggle={(e) => setAdvancedOpen((e.target as HTMLDetailsElement).open)}
      >
        <summary>Advanced: handler trace</summary>
        {advancedOpen ? <ExposurePathAdvanced client={client} /> : null}
      </details>
    </div>
  );
}

function selectionError(
  result: Exclude<ExposureServiceSelectionResult, { status: "resolved" }>,
): string {
  switch (result.status) {
    case "ambiguous":
      if (result.truncated) {
        return `The bounded resolver found ${result.candidates.length} authorized candidate${
          result.candidates.length === 1 ? "" : "s"
        } for “${result.query}”, but more may exist. Keep typing or choose a canonical workload:… handle.`;
      }
      return `Multiple authorized services match “${result.query}”. Choose one canonical service: ${result.candidates
        .map((candidate) => `${candidate.displayName} (${candidate.canonicalId})`)
        .join(", ")}.`;
    case "not_authorized":
      return "Your active session is not authorized to use service resolution.";
    case "not_found":
      return `No authorized service matches “${result.query}”. Choose an available service or paste a canonical workload:… handle.`;
    case "unavailable":
      return "Service resolution is temporarily unavailable. The prior ingress result was cleared.";
  }
}
