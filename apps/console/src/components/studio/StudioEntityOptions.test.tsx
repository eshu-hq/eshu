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

  it("refuses to arbitrarily resolve duplicate labels and exposes data-value/data-option-value + onSelectOption", () => {
    const dupOptions = buildRepoPickerOptions([
      { id: "repository:r1", name: "runner", repoSlug: "alpha/runner" },
      { id: "repository:r2", name: "runner", repoSlug: "beta/runner" },
    ]);
    expect(resolveExactEntityValue("runner", dupOptions)).toBe("runner");
    expect(resolveExactEntityValue("repository:r2", dupOptions)).toBe("repository:r2");

    const onChange = vi.fn();
    const onSelectOption = vi.fn();
    render(
      <StudioEntityPicker
        allowCustom
        label="Repository"
        onChange={onChange}
        onSelectOption={onSelectOption}
        options={dupOptions}
        value="repository:r1"
      />,
    );

    const input = screen.getByRole("combobox", { name: "Repository" });
    expect(input).toHaveAttribute("data-value", "repository:r1");
    expect(input).toHaveValue("runner");

    // Blur commits custom text via onChange without triggering onSelectOption.
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "custom-repo" } });
    fireEvent.blur(input);
    expect(onChange).toHaveBeenCalledWith("custom-repo");
    expect(onSelectOption).not.toHaveBeenCalled();

    // Selecting an explicit option triggers onSelectOption with the exact option.
    fireEvent.focus(input);
    const secondOption = screen
      .getAllByRole("option")
      .find((el) => el.getAttribute("data-option-value") === "repository:r2");
    expect(secondOption).toBeDefined();
    if (secondOption) fireEvent.mouseDown(secondOption);
    expect(onSelectOption).toHaveBeenCalledWith(
      expect.objectContaining({ value: "repository:r2" }),
    );
  });
});
