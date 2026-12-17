// components/studio/StudioEntityOptions.test.tsx
// Tests shared repository/service picker option builders and live query
// tracking / accessible label overrides on StudioEntityPicker.

import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  buildRepoPickerOptions,
  buildServicePickerOptions,
  resolveExactEntityValue,
  StudioEntityPicker,
} from "./index";

describe("studioEntityOptions", () => {
  it("deduplicates repositories while preserving first metadata and repoSlug subtitle", () => {
    const opts = buildRepoPickerOptions([
      {
        id: "repository:r1",
        name: "checkout-service",
        repoSlug: "payments/checkout-service",
        role: "service",
      },
      {
        id: "repository:r1",
        name: "checkout-service",
      },
      {
        id: "repository:r2",
        name: "auth-gateway",
        repoSlug: "identity/auth-gateway",
      },
    ]);

    expect(opts).toHaveLength(2);
    expect(opts[0]?.label).toBe("auth-gateway");
    expect(opts[1]?.label).toBe("checkout-service");
    expect(opts[1]?.subtitle).toBe("payments/checkout-service");
    expect(opts[1]?.badge).toBe("service");
  });

  it("builds service picker options in name or canonical ID mode", () => {
    const services = [
      {
        domain: "payments",
        id: "service:checkout-api",
        lang: "Go",
        name: "checkout-api",
        owner: "payments-core",
      },
    ];
    const byName = buildServicePickerOptions(services, "name");
    expect(byName[0]?.value).toBe("checkout-api");
    expect(byName[0]?.subtitle).toBe("payments · payments-core");
    expect(byName[0]?.badge).toBe("Go");

    const byId = buildServicePickerOptions(services, "id");
    expect(byId[0]?.value).toBe("service:checkout-api");
  });
});

describe("StudioEntityPicker live query and ariaLabel support", () => {
  it("emits onQueryChange during typing and clears it on option selection", () => {
    const onChange = vi.fn();
    const onQueryChange = vi.fn();
    const options = buildRepoPickerOptions([
      { id: "repository:r1", name: "checkout-service", repoSlug: "payments/checkout-service" },
    ]);

    render(
      <StudioEntityPicker
        allowCustom
        ariaLabel="Repository selector"
        hideLabel
        label="Repository"
        onChange={onChange}
        onQueryChange={onQueryChange}
        options={options}
        value=""
      />,
    );

    const input = screen.getByLabelText("Repository selector");
    fireEvent.change(input, { target: { value: "checkout-service" } });
    expect(onQueryChange).toHaveBeenLastCalledWith("checkout-service");
    expect(resolveExactEntityValue("checkout-service", options)).toBe("repository:r1");

    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("repository:r1");
    expect(onQueryChange).toHaveBeenLastCalledWith("");
  });
});
