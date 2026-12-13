import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { IacPage } from "./IacPage";
import { LocationProbe, renderIacPage } from "./iacPageTestSupport";
import { demoModel } from "../console/demoModel";

// IacPage owns the ?tab= contract (#12728): switching views keeps the applied
// Resources filters in the URL, and returning to Resources drops only ?tab=.
describe("IacPage workbench tabs", () => {
  it("keeps applied resource filters across a catalog round trip", async () => {
    renderIacPage(
      <>
        <IacPage model={demoModel} sourceLabel="demo fixtures" />
        <LocationProbe />
      </>,
      ["/iac?kind=module&q=network"],
    );

    expect(screen.getByLabelText("Filter by kind")).toHaveValue("module");

    fireEvent.click(screen.getByRole("tab", { name: "Module catalog" }));
    await waitFor(() =>
      expect(screen.getByTestId("iac-location")).toHaveTextContent(
        "/iac?kind=module&q=network&tab=modules",
      ),
    );
    expect(screen.getByRole("heading", { name: "IaC Inventory" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Filter by kind")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Resources" }));
    await waitFor(() =>
      expect(screen.getByTestId("iac-location")).toHaveTextContent(
        /^\/iac\?kind=module&q=network$/,
      ),
    );
    expect(screen.getByLabelText("Filter by kind")).toHaveValue("module");
    expect(screen.getByLabelText("Search IaC resources")).toHaveValue("network");
  });
});
