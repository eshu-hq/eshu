import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { AdminAuditPanel } from "./AdminAuditPanel";
import { AdminRolesPanel } from "./AdminRolesPanel";
import type { EshuApiClient } from "../../api/client";

describe("Admin workbench panel enhancements", () => {
  it("AdminRolesPanel collapses roles with >3 grants behind a toggle and filters by role/grant text", async () => {
    const client = {
      getJson: async () => ({
        roles: [
          {
            role_id: "owner",
            status: "active",
            built_in: true,
            grants: [
              {
                grant_id: "g1",
                action: "read",
                feature: "audit",
                data_class: "meta",
                scope_class: "tenant",
              },
              {
                grant_id: "g2",
                action: "manage",
                feature: "tokens",
                data_class: "meta",
                scope_class: "tenant",
              },
              {
                grant_id: "g3",
                action: "manage",
                feature: "roles",
                data_class: "meta",
                scope_class: "tenant",
              },
              {
                grant_id: "g4",
                action: "read",
                feature: "cloud_iac",
                data_class: "meta",
                scope_class: "tenant",
              },
            ],
          },
          {
            role_id: "viewer",
            status: "active",
            built_in: false,
            grants: [
              {
                grant_id: "g5",
                action: "read",
                feature: "ask_search",
                data_class: "public",
                scope_class: "repo",
              },
            ],
          },
        ],
      }),
    } as unknown as EshuApiClient;

    render(<AdminRolesPanel client={client} />);
    const toggle = await screen.findByRole("button", { name: "Show 4 grants" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText(/cloud_iac/)).not.toBeInTheDocument();

    fireEvent.click(toggle);
    expect(screen.getByRole("button", { name: "Hide 4 grants" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(screen.getByText(/cloud_iac/)).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Filter roles and grants"), {
      target: { value: "ask_search" },
    });
    expect(screen.getByText("viewer")).toBeInTheDocument();
    expect(screen.queryByText("owner")).not.toBeInTheDocument();
  });

  it("AdminAuditPanel filters events by decision pill and search query", async () => {
    const client = {
      getJson: async (path: string) => {
        if (path.endsWith("/audit/summary")) {
          return {
            total: 2,
            allowed: 1,
            denied: 1,
            unavailable: 0,
            last_occurred_at: "2026-12-15T00:00:00Z",
          };
        }
        return {
          events: [
            {
              event_type: "bootstrap",
              decision: "allowed",
              reason_code: "ok",
              occurred_at: "2026-12-15T00:00:00Z",
            },
            {
              event_type: "idp_config_change",
              decision: "denied",
              reason_code: "test_failed",
              occurred_at: "2026-12-15T00:01:00Z",
            },
          ],
        };
      },
    } as unknown as EshuApiClient;

    render(<AdminAuditPanel client={client} />);
    expect(await screen.findByText("bootstrap")).toBeInTheDocument();
    expect(screen.getByText("idp_config_change")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Denied (1)" }));
    expect(screen.getByText("idp_config_change")).toBeInTheDocument();
    expect(screen.queryByText("bootstrap")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "All (2)" }));
    fireEvent.change(screen.getByLabelText("Filter audit events"), {
      target: { value: "bootstrap" },
    });
    expect(screen.getByText("bootstrap")).toBeInTheDocument();
    expect(screen.queryByText("idp_config_change")).not.toBeInTheDocument();
  });
});
