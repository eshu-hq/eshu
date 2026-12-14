import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { RouterSafeLink } from "./RouterSafeLink";

describe("RouterSafeLink", () => {
  it("navigates client-side inside a router", () => {
    render(
      <MemoryRouter initialEntries={["/from"]}>
        <Routes>
          <Route
            element={
              <RouterSafeLink aria-label="Go to target" className="mono" to="/to?x=1">
                target
              </RouterSafeLink>
            }
            path="/from"
          />
          <Route element={<p>arrived</p>} path="/to" />
        </Routes>
      </MemoryRouter>,
    );
    const link = screen.getByRole("link", { name: "Go to target" });
    expect(link).toHaveAttribute("href", "/to?x=1");
    expect(link).toHaveClass("mono");
    fireEvent.click(link);
    expect(screen.getByText("arrived")).toBeInTheDocument();
  });

  it("falls back to a plain anchor with the same href outside a router", () => {
    render(
      <RouterSafeLink className="mono" to="/repositories/r1/source?path=a.go">
        a.go
      </RouterSafeLink>,
    );
    const link = screen.getByRole("link", { name: "a.go" });
    expect(link.tagName).toBe("A");
    expect(link).toHaveAttribute("href", "/repositories/r1/source?path=a.go");
    expect(link).toHaveClass("mono");
  });
});
