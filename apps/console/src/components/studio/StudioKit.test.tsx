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
    expect(formatCompactCount(999_950)).toBe("1M");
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

  it("supports headingLevel={1} when StudioHeader owns the page h1", () => {
    render(<StudioHeader headingLevel={1} title="Entity Workspace" />);
    expect(screen.getByRole("heading", { level: 1, name: "Entity Workspace" })).toBeInTheDocument();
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
    expect(input).toHaveAttribute("placeholder", "org/payments-gateway");
    // WAI-ARIA: aria-selected tracks committed selection; aria-activedescendant tracks highlight.
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const opts = screen.getAllByRole("option");
    expect(opts[0]).toHaveAttribute("aria-selected", "true");
    expect(opts[1]).toHaveAttribute("aria-selected", "false");
    expect(input).toHaveAttribute("aria-activedescendant", opts[1]?.id);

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

  it("never clears an existing selection when typing and deleting search text", () => {
    const onChange = vi.fn();
    render(
      <StudioEntityPicker
        label="Repository"
        options={REPO_OPTIONS}
        value="repository:r_2136d26e"
        onChange={onChange}
      />,
    );

    const input = screen.getByRole("combobox", { name: "Repository" });
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "x" } });
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.blur(input);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("closes only the picker listbox on Escape when rendered inside StudioDrawer", () => {
    const onClose = vi.fn();
    render(
      <StudioDrawer open title="Edit provider" onClose={onClose}>
        <StudioEntityPicker label="Repository" options={REPO_OPTIONS} value="" onChange={vi.fn()} />
      </StudioDrawer>,
    );

    const input = screen.getByRole("combobox", { name: "Repository" });
    fireEvent.focus(input);
    expect(screen.getByRole("listbox", { name: "Repository" })).toBeInTheDocument();

    fireEvent.keyDown(input, { key: "Escape" });
    expect(screen.queryByRole("listbox", { name: "Repository" })).not.toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("preserves current selection and lets Enter submit when focused without typing or arrowing", () => {
    const onChange = vi.fn();
    render(
      <StudioEntityPicker
        allowCustom
        label="Repository"
        options={REPO_OPTIONS}
        value="repository:r_99a1b04c"
        onChange={onChange}
      />,
    );

    const input = screen.getByRole("combobox", { name: "Repository" });
    fireEvent.focus(input);
    const opts = screen.getAllByRole("option");
    expect(input).toHaveAttribute("aria-activedescendant", opts[1]?.id);

    const notPrevented = fireEvent.keyDown(input, { key: "Enter" });

    expect(notPrevented).toBe(true);
    expect(onChange).not.toHaveBeenCalled();
    expect(input).toHaveAttribute("data-value", "repository:r_99a1b04c");
    expect(screen.queryByRole("listbox", { name: "Repository" })).not.toBeInTheDocument();

    // Pressing ArrowDown after focus advances from the selected option (index 1 -> index 2) and Enter commits it.
    fireEvent.focus(input);
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("repository:r_77c0de11");
  });
});

describe("StudioMultiEntityPicker", () => {
  it("prevents duplicating an already-selected entity by its human label when allowCustom is enabled", () => {
    const onChange = vi.fn();
    render(
      <StudioMultiEntityPicker
        allowCustom
        label="Repositories"
        options={REPO_OPTIONS}
        values={["repository:r_2136d26e"]}
        onChange={onChange}
      />,
    );

    const input = screen.getByRole("combobox", { name: "Repositories" });
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "org/payments-gateway" } });
    expect(screen.getByText("Already selected.")).toBeInTheDocument();
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.blur(input);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("commits custom values on blur consistently and surfaces maxItems feedback", () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <StudioMultiEntityPicker
        allowCustom
        label="Repositories"
        maxItems={2}
        options={REPO_OPTIONS}
        values={["repository:r_2136d26e"]}
        onChange={onChange}
      />,
    );

    const input = screen.getByRole("combobox", { name: "Repositories" });
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "custom-repo" } });
    fireEvent.blur(input);
    expect(onChange).toHaveBeenCalledWith(["repository:r_2136d26e", "custom-repo"]);

    rerender(
      <StudioMultiEntityPicker
        allowCustom
        label="Repositories"
        maxItems={2}
        options={REPO_OPTIONS}
        values={["repository:r_2136d26e", "repository:r_99a1b04c"]}
        onChange={onChange}
      />,
    );
    expect(screen.getByText("Maximum 2 selected.")).toBeInTheDocument();
  });

  it("keeps drawer open when pressing Escape to dismiss multi-picker listbox", () => {
    const onClose = vi.fn();
    render(
      <StudioDrawer open title="CODEOWNERS scope" onClose={onClose}>
        <StudioMultiEntityPicker
          label="Repositories"
          options={REPO_OPTIONS}
          values={[]}
          onChange={vi.fn()}
        />
      </StudioDrawer>,
    );

    const input = screen.getByRole("combobox", { name: "Repositories" });
    fireEvent.focus(input);
    expect(screen.getByRole("listbox", { name: "Repositories" })).toBeInTheDocument();
    fireEvent.keyDown(input, { key: "Escape" });
    expect(screen.queryByRole("listbox", { name: "Repositories" })).not.toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();

    // ArrowUp on closed multi-picker opens listbox and highlights the last option.
    fireEvent.keyDown(input, { key: "ArrowUp" });
    const opts = screen.getAllByRole("option");
    expect(opts).toHaveLength(3);
    expect(input).toHaveAttribute("aria-activedescendant", opts[2]?.id);
    expect(opts[2]).toHaveAttribute("aria-selected", "false");
  });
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

  it("opens drawer dialog, traps Tab focus, guards drag-to-backdrop, and closes via Escape", () => {
    const onClose = vi.fn();
    const { container } = render(
      <StudioDrawer open title="Service inspector" subtitle="Tier 1" onClose={onClose}>
        <button type="button">Action</button>
      </StudioDrawer>,
    );
    const dialog = screen.getByRole("dialog", { name: "Service inspector" });
    expect(dialog).toBeInTheDocument();

    const closeBtn = screen.getByRole("button", { name: "Close Service inspector" });
    const actionBtn = screen.getByRole("button", { name: "Action" });
    actionBtn.focus();
    fireEvent.keyDown(dialog, { key: "Tab" });
    expect(document.activeElement).toBe(closeBtn);
    fireEvent.keyDown(dialog, { key: "Tab", shiftKey: true });
    expect(document.activeElement).toBe(actionBtn);

    // Mousedown inside dialog + mouseup/click on backdrop must NOT close the drawer.
    const backdrop = container.querySelector(".studio-drawer-backdrop");
    expect(backdrop).not.toBeNull();
    fireEvent.mouseDown(dialog);
    fireEvent.click(backdrop!);
    expect(onClose).not.toHaveBeenCalled();

    // Direct backdrop mousedown + click closes.
    fireEvent.mouseDown(backdrop!);
    fireEvent.click(backdrop!);
    expect(onClose).toHaveBeenCalledTimes(1);

    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(2);
  });

  it("restores focus to the opening trigger when the drawer closes", () => {
    const { rerender } = render(
      <>
        <button type="button">Open inspector</button>
        <StudioDrawer open={false} title="Inspector" onClose={vi.fn()}>
          <p>Body</p>
        </StudioDrawer>
      </>,
    );
    const trigger = screen.getByRole("button", { name: "Open inspector" });
    trigger.focus();
    expect(document.activeElement).toBe(trigger);

    rerender(
      <>
        <button type="button">Open inspector</button>
        <StudioDrawer open title="Inspector" onClose={vi.fn()}>
          <p>Body</p>
        </StudioDrawer>
      </>,
    );
    expect(document.activeElement).toBe(screen.getByRole("dialog", { name: "Inspector" }));

    rerender(
      <>
        <button type="button">Open inspector</button>
        <StudioDrawer open={false} title="Inspector" onClose={vi.fn()}>
          <p>Body</p>
        </StudioDrawer>
      </>,
    );
    expect(document.activeElement).toBe(trigger);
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
    for (const file of [
      "StudioEntityPicker.tsx",
      "StudioMultiEntityPicker.tsx",
      "StudioDrawer.tsx",
    ]) {
      const src = fs.readFileSync(path.join(studioDir, file), "utf8");
      expect(src).toMatch(/^import "\.\/studioOverlays\.css";$/m);
    }

    const adminCss = fs.readFileSync(
      path.resolve(__dirname, "../../pages/admin/adminIdentityStudio.css"),
      "utf8",
    );
    expect(adminCss).toMatch(
      /\.admin-provider-table\s+\.provider-label-cell\s*\{[^}]*display:\s*flex;[^}]*flex-wrap:\s*nowrap;/,
    );
    expect(adminCss).toMatch(/\.admin-catalog-brand\s*\{[^}]*white-space:\s*nowrap;/);
    expect(adminCss).toMatch(/\.admin-catalog-brand\s+strong\s*\{[^}]*text-overflow:\s*ellipsis;/);
  });
});
