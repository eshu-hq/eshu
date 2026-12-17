// components/studio/StudioKit.test.tsx
// Unit, keyboard accessibility, entity-picker ID resolution, and CSS-guard
// regression tests for the Wave 0 Shared Studio Design Kit.

import fs from "node:fs";
import path from "node:path";

import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  fmtRelative,
  fmtTimestamp,
  formatCompactCount,
  isZeroTimestamp,
  shortId,
  StudioBentoStrip,
  StudioCommandBar,
  StudioDrawer,
  StudioEntityPicker,
  StudioHeader,
  StudioMultiEntityPicker,
  StudioTableRegion,
  type StudioEntityOption,
} from "./index";

const REPO_OPTIONS: readonly StudioEntityOption[] = [
  {
    badge: "Go",
    label: "org/payments-gateway",
    subtitle: "repository:r_2136d26e",
    value: "repository:r_2136d26e",
  },
  {
    badge: "TS",
    label: "org/checkout-web",
    subtitle: "repository:r_99a1b04c",
    value: "repository:r_99a1b04c",
  },
  {
    badge: "HCL",
    label: "org/iac-eks-platform",
    subtitle: "repository:r_77c0de11",
    value: "repository:r_77c0de11",
  },
];

describe("studioFormat", () => {
  it("guards Go zero time.Time and invalid dates", () => {
    expect(isZeroTimestamp(undefined)).toBe(true);
    expect(isZeroTimestamp("")).toBe(true);
    expect(isZeroTimestamp("0001-01-01T00:00:00Z")).toBe(true);
    expect(isZeroTimestamp("not-a-date")).toBe(true);
    expect(fmtTimestamp("0001-01-01T00:00:00Z")).toBe("—");
    expect(fmtRelative("0001-01-01T00:00:00Z")).toBe("—");
  });

  it("formats relative ages, short IDs, and compact counts", () => {
    const now = Date.parse("2026-12-17T15:00:00Z");
    expect(fmtRelative("2026-12-17T14:59:30Z", now)).toBe("just now");
    expect(fmtRelative("2026-12-17T14:46:00Z", now)).toBe("14m ago");
    expect(fmtRelative("2026-12-17T11:00:00Z", now)).toBe("4h ago");
    expect(fmtRelative("2026-12-15T15:00:00Z", now)).toBe("2d ago");
    expect(shortId("pc_334b702b51fd2ec16a002dda36ca6526")).toBe("pc_334b7…a6526");
    expect(shortId("short-id")).toBe("short-id");
    expect(formatCompactCount(null)).toBe("—");
    expect(formatCompactCount(412)).toBe("412");
    expect(formatCompactCount(1480)).toBe("1.5k");
    expect(formatCompactCount(14800)).toBe("15k");
    expect(formatCompactCount(2_300_000)).toBe("2.3M");
  });
});

describe("StudioHeader and StudioBentoStrip", () => {
  it("renders title, description, badge, actions, and clickable Bento filter tiles", () => {
    const onSelect = vi.fn();
    render(
      <>
        <StudioHeader
          title="Service Catalog"
          badge={<span>Graph-backed</span>}
          description="Services linked to repos and runtime deployments."
          actions={<button type="button">Add</button>}
        />
        <StudioBentoStrip
          ariaLabel="Catalog posture"
          tiles={[
            {
              active: true,
              id: "all",
              kicker: "Indexed Services",
              onSelect,
              sub: "348 services",
              tone: "teal",
              value: 412,
            },
            {
              id: "drift",
              kicker: "Catalog Drift",
              sub: "Manifest parity",
              tone: "ember",
              value: 7,
            },
          ]}
        />
      </>,
    );

    expect(screen.getByRole("heading", { name: "Service Catalog" })).toBeInTheDocument();
    const filterBtn = screen.getByRole("button", { name: /Indexed Services/i });
    expect(filterBtn).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(filterBtn);
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(screen.getByText("Catalog Drift")).toBeInTheDocument();
  });
});

describe("StudioCommandBar", () => {
  it("handles search input, clear button, filter chips, and layout switcher", () => {
    const onSearch = vi.fn();
    const onFilter = vi.fn();
    const onView = vi.fn();
    render(
      <StudioCommandBar
        searchValue="payments"
        onSearchChange={onSearch}
        filters={[
          { id: "all", label: "All", count: 412 },
          { id: "unlinked", label: "Unlinked", count: 14 },
        ]}
        activeFilter="all"
        onFilterChange={onFilter}
        viewMode="table"
        onViewModeChange={onView}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Clear filter" }));
    expect(onSearch).toHaveBeenCalledWith("");

    fireEvent.click(screen.getByRole("button", { name: /Unlinked/i }));
    expect(onFilter).toHaveBeenCalledWith("unlinked");

    fireEvent.click(screen.getByRole("button", { name: "Cards" }));
    expect(onView).toHaveBeenCalledWith("cards");
  });
});

describe("StudioEntityPicker", () => {
  it("displays human repository name for an opaque backend ID and resolves selection by name", () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <StudioEntityPicker
        label="Repository"
        options={REPO_OPTIONS}
        value="repository:r_2136d26e"
        onChange={onChange}
      />,
    );

    const input = screen.getByRole("combobox", { name: "Repository" });
    expect(input).toHaveValue("org/payments-gateway");

    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "checkout" } });
    const listbox = screen.getByRole("listbox", { name: "Repository" });
    expect(listbox).toHaveTextContent("org/checkout-web");
    expect(listbox).not.toHaveTextContent("org/payments-gateway");

    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("repository:r_99a1b04c");

    rerender(
      <StudioEntityPicker
        label="Repository"
        options={REPO_OPTIONS}
        value="repository:r_99a1b04c"
        onChange={onChange}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Clear Repository" }));
    expect(onChange).toHaveBeenCalledWith("");
  });

  it("supports keyboard navigation and optional custom values", () => {
    const onChange = vi.fn();
    render(
      <StudioEntityPicker
        allowCustom
        label="Owner"
        options={REPO_OPTIONS}
        value=""
        onChange={onChange}
      />,
    );

    const input = screen.getByRole("combobox", { name: "Owner" });
    fireEvent.focus(input);
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("repository:r_99a1b04c");

    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "@custom-team" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("@custom-team");
  });
});

describe("StudioMultiEntityPicker", () => {
  it("adds repositories by human name, renders human chips, and removes via button or Backspace", () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <StudioMultiEntityPicker
        label="Repositories"
        options={REPO_OPTIONS}
        values={["repository:r_2136d26e"]}
        onChange={onChange}
      />,
    );

    expect(screen.getByText("org/payments-gateway")).toBeInTheDocument();

    const input = screen.getByRole("combobox", { name: "Repositories" });
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "eks" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith(["repository:r_2136d26e", "repository:r_77c0de11"]);

    rerender(
      <StudioMultiEntityPicker
        label="Repositories"
        options={REPO_OPTIONS}
        values={["repository:r_2136d26e", "repository:r_77c0de11"]}
        onChange={onChange}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Remove org/iac-eks-platform" }));
    expect(onChange).toHaveBeenCalledWith(["repository:r_2136d26e"]);

    fireEvent.keyDown(input, { key: "Backspace" });
    expect(onChange).toHaveBeenCalledWith(["repository:r_2136d26e"]);
  });
});

describe("StudioTableRegion and StudioDrawer", () => {
  it("wraps tables in a keyboard-focusable scroll region", () => {
    render(
      <StudioTableRegion ariaLabel="Services table">
        <table>
          <tbody>
            <tr>
              <td>payments-gateway</td>
            </tr>
          </tbody>
        </table>
      </StudioTableRegion>,
    );
    const region = screen.getByRole("region", { name: "Services table" });
    expect(region).toHaveAttribute("tabindex", "0");
  });

  it("opens drawer dialog and closes via Escape or close button", () => {
    const onClose = vi.fn();
    render(
      <StudioDrawer open title="Service inspector" subtitle="Tier 1" onClose={onClose}>
        <p>Body content</p>
      </StudioDrawer>,
    );
    const dialog = screen.getByRole("dialog", { name: "Service inspector" });
    expect(dialog).toBeInTheDocument();
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Close Service inspector" }));
    expect(onClose).toHaveBeenCalledTimes(2);
  });
});

describe("Wave 0 CSS & /admin 1280px wrap guards", () => {
  it("keeps direct studioPrimitives.css imports and no-wrap admin provider cell rules", () => {
    const studioDir = path.resolve(__dirname);
    for (const file of [
      "StudioHeader.tsx",
      "StudioBentoStrip.tsx",
      "StudioCommandBar.tsx",
      "StudioTableRegion.tsx",
    ]) {
      const src = fs.readFileSync(path.join(studioDir, file), "utf8");
      expect(src).toMatch(/^import "\.\/studioPrimitives\.css";$/m);
    }
    for (const file of ["StudioEntityPicker.tsx", "StudioDrawer.tsx"]) {
      const src = fs.readFileSync(path.join(studioDir, file), "utf8");
      expect(src).toMatch(/^import "\.\/studioOverlays\.css";$/m);
    }

    const adminCss = fs.readFileSync(
      path.resolve(__dirname, "../../pages/admin/adminIdentityStudio.css"),
      "utf8",
    );
    expect(adminCss).toContain(".admin-provider-table .provider-label-cell");
    expect(adminCss).toContain("flex-wrap: nowrap");
    expect(adminCss).toContain(".admin-catalog-brand");
    expect(adminCss).toContain("white-space: nowrap");
  });
});
