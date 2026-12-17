import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { parseAmbiguousServiceError, StudioAmbiguousPicker } from "./StudioAmbiguousPicker";
import type { EshuError } from "../../api/envelope";

describe("StudioAmbiguousPicker", () => {
  it("extracts deduplicated candidates from a 409 ambiguous EshuError envelope", () => {
    const err: EshuError = {
      code: "ambiguous",
      details: {
        candidates: [
          {
            environment: "prod",
            kind: "service",
            repo_id: "repository:r_111",
            repo_name: "payments-core",
            service_id: "workload:repository:r_111:checkout-api",
            service_name: "checkout-api",
          },
          {
            environment: "staging",
            kind: "service",
            legacy_id: true,
            repo_id: "repository:r_222",
            repo_name: "payments-edge",
            service_id: "workload:checkout-api",
            service_name: "checkout-api",
          },
          {
            service_id: "workload:repository:r_111:checkout-api",
            service_name: "checkout-api",
          },
        ],
        selector: "checkout-api",
        status: "ambiguous",
        truncated: false,
      },
      message: 'service selector "checkout-api" matched multiple services',
    };

    const parsed = parseAmbiguousServiceError(err);
    expect(parsed).not.toBeNull();
    expect(parsed?.selector).toBe("checkout-api");
    expect(parsed?.candidates).toHaveLength(2);
    expect(parsed?.candidates[0]).toMatchObject({
      environment: "prod",
      repoName: "payments-core",
      serviceId: "workload:repository:r_111:checkout-api",
    });
    expect(parsed?.candidates[1]).toMatchObject({
      legacyId: true,
      serviceId: "workload:checkout-api",
    });
  });

  it("renders clickable candidate cards and notifies onSelect", () => {
    const onSelect = vi.fn();
    render(
      <StudioAmbiguousPicker
        candidates={[
          {
            environment: "prod",
            kind: "service",
            legacyId: false,
            repoId: "repository:r_1",
            repoName: "billing-api",
            serviceId: "workload:repository:r_1:billing",
            serviceName: "billing",
          },
        ]}
        onSelect={onSelect}
        selector="billing"
      />,
    );

    fireEvent.click(screen.getByRole("listitem"));
    expect(onSelect).toHaveBeenCalledWith(
      expect.objectContaining({ serviceId: "workload:repository:r_1:billing" }),
    );
  });
});
