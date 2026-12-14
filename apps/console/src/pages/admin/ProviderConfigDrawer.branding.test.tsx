// pages/admin/ProviderConfigDrawer.branding.test.tsx
// TDD tests for display_label and brand_preset controls in ProviderConfigDrawer (#12778).
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ProviderConfigDrawer } from "./ProviderConfigDrawer";
import type { AdminProviderConfigItem } from "../../api/adminProviderConfig";
import type { EshuApiClient } from "../../api/client";

function makeClient(postJson: (path: string, body: unknown) => Promise<unknown>): EshuApiClient {
  return { postJson: vi.fn(postJson) } as unknown as EshuApiClient;
}

describe("ProviderConfigDrawer — display_label & brand_preset (#12778)", () => {
  it("renders Display label (maxLength 64) and Brand preset across OIDC, SAML, and GitHub", async () => {
    let submitted: Record<string, unknown> | null = null;
    const client = makeClient(async (_path, body) => {
      submitted = body as Record<string, unknown>;
      return {
        provider_config_id: "pc_1",
        revision_id: "rev_1",
        status: "draft",
        changed: true,
      };
    });

    render(
      <ProviderConfigDrawer
        client={client}
        baseUrl="https://eshu.example.test"
        onClose={vi.fn()}
        onSaved={vi.fn()}
      />,
    );

    const labelInput = screen.getByLabelText("Display label") as HTMLInputElement;
    const presetSelect = screen.getByLabelText("Brand preset") as HTMLSelectElement;
    expect(labelInput.maxLength).toBe(64);
    expect(labelInput.placeholder).toBe("Single sign-on (OIDC)");

    // Select Okta preset for OIDC — placeholder updates to Okta.
    fireEvent.change(presetSelect, { target: { value: "okta" } });
    expect(labelInput.placeholder).toBe("Okta");
    fireEvent.change(labelInput, { target: { value: "Corp Okta" } });
    fireEvent.change(screen.getByLabelText("Issuer"), {
      target: { value: "https://idp.example.test" },
    });
    fireEvent.change(screen.getByLabelText("Client ID"), { target: { value: "c1" } });
    fireEvent.change(screen.getByLabelText("Client secret"), { target: { value: "s1" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByText(/Saved as draft/);
    expect(submitted).toMatchObject({
      provider_kind: "oidc",
      display_label: "Corp Okta",
      brand_preset: "okta",
    });
  });

  it("disables incompatible brand presets per kind", () => {
    render(
      <ProviderConfigDrawer
        client={makeClient(async () => ({}))}
        baseUrl="https://eshu.example.test"
        onClose={vi.fn()}
        onSaved={vi.fn()}
      />,
    );

    // OIDC allows Default, Okta, OIDC; disables GitHub and SAML.
    expect(screen.getByRole("option", { name: "GitHub" })).toBeDisabled();
    expect(screen.getByRole("option", { name: "SAML" })).toBeDisabled();
    expect(screen.getByRole("option", { name: "Okta" })).not.toBeDisabled();

    // Switch to GitHub: allows Default and GitHub; disables Okta, OIDC, SAML.
    fireEvent.click(screen.getByRole("radio", { name: "GitHub" }));
    expect(screen.getByRole("option", { name: "GitHub" })).not.toBeDisabled();
    expect(screen.getByRole("option", { name: "Okta" })).toBeDisabled();

    // Switch to SAML: allows Default, Okta, SAML; disables GitHub and OIDC.
    fireEvent.click(screen.getByRole("radio", { name: "SAML" }));
    expect(screen.getByRole("option", { name: "Okta" })).not.toBeDisabled();
    expect(screen.getByRole("option", { name: "SAML" })).not.toBeDisabled();
    expect(screen.getByRole("option", { name: "GitHub" })).toBeDisabled();
    expect(screen.getByRole("option", { name: "OIDC" })).toBeDisabled();
  });

  it("pre-populates display_label and brand_preset in edit mode and submits empty strings when cleared", async () => {
    let submitted: Record<string, unknown> | null = null;
    const client = makeClient(async (_path, body) => {
      submitted = body as Record<string, unknown>;
      return {
        provider_config_id: "pc_existing",
        revision_id: "rev_2",
        status: "draft",
        changed: true,
      };
    });
    const existing: AdminProviderConfigItem = {
      provider_config_id: "pc_existing",
      provider_kind: "external_oidc",
      status: "active",
      display_label: "Engineering Okta",
      brand_preset: "okta",
      configuration: {
        issuer: "https://idp.example.test",
        client_id: "client-1",
      },
      has_secret: true,
      shadowed_by_environment: false,
      managed_by: "database",
    };

    render(
      <ProviderConfigDrawer
        client={client}
        baseUrl="https://eshu.example.test"
        existing={existing}
        onClose={vi.fn()}
        onSaved={vi.fn()}
      />,
    );

    const labelInput = screen.getByLabelText("Display label") as HTMLInputElement;
    const presetSelect = screen.getByLabelText("Brand preset") as HTMLSelectElement;
    expect(labelInput.value).toBe("Engineering Okta");
    expect(presetSelect.value).toBe("okta");

    // Clear both fields and save with resupplied secret.
    fireEvent.change(labelInput, { target: { value: "" } });
    fireEvent.change(presetSelect, { target: { value: "" } });
    fireEvent.change(screen.getByLabelText("Client secret"), { target: { value: "new-sec" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByText(/Saved as draft/);
    expect(submitted).toMatchObject({
      display_label: "",
      brand_preset: "",
    });
  });
});
