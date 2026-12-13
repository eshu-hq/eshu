import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { envelope, renderDriftPage } from "./cloudDriftTestSupport";
import { EshuApiHttpError } from "../../api/client";
import type { EshuApiClient } from "../../api/client";
import { createDemoApiClient } from "../../api/demoClient";

const TF_URL = "/cloud-drift?tab=terraform&tf_scope_id=state_snapshot:s3:demo-prod";

function location(): string {
  return screen.getByTestId("drift-location").textContent ?? "";
}

function inspectButton(address: string): HTMLElement {
  const row = screen.getByText(address).closest("tr");
  if (row === null) throw new Error(`no row for ${address}`);
  return within(row).getByRole("button", { name: /Inspect evidence/ });
}

describe("Terraform config-vs-state drift tab", () => {
  it("renders the story, outcome groups, limitations, and an evidence inspector", async () => {
    renderDriftPage(TF_URL, createDemoApiClient());

    expect(await screen.findByText("aws_instance.api")).toBeInTheDocument();
    expect(
      screen.getByText(/6 active Terraform config-vs-state drift findings/),
    ).toBeInTheDocument();
    expect(screen.getByText("derived · 2")).toBeInTheDocument();
    expect(screen.getByText("exact · 4")).toBeInTheDocument();
    expect(screen.getByText("Read-model note and limitations")).toBeInTheDocument();
    expect(screen.getByText(/graph projection remains deferred/)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Evidence atoms inspector" })).toBeNull();

    const button = inspectButton("aws_instance.api");
    expect(button).toHaveTextContent("Inspect evidence (5)");
    fireEvent.click(button);
    const inspector = screen.getByRole("region", { name: "Evidence atoms inspector" });
    expect(inspector.tagName).toBe("DIV");
    expect(
      within(inspector).getByText("terraform_state_resource_prior_generation"),
    ).toBeInTheDocument();
    expect(within(inspector).getAllByText(/git-repository-scope:demo-infra-live/)).toHaveLength(1);
    expect(inspector).not.toContainElement(document.activeElement as HTMLElement);
    expect(document.querySelectorAll("[role='dialog']")).toHaveLength(0);

    fireEvent.click(within(inspector).getByRole("button", { name: "Close inspector" }));
    expect(screen.queryByRole("region", { name: "Evidence atoms inspector" })).toBeNull();
  });

  it("writes filters to tf_* keys and drops a selection that leaves the result set", async () => {
    renderDriftPage(TF_URL, createDemoApiClient());
    fireEvent.click(
      inspectButton(await screen.findByText("aws_instance.api").then(() => "aws_instance.api")),
    );
    expect(screen.getByRole("region", { name: "Evidence atoms inspector" })).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Outcome"), { target: { value: "derived" } });
    fireEvent.click(screen.getByRole("button", { name: "Load config-state drift" }));

    await waitFor(() => expect(location()).toContain("tf_outcome=derived"));
    expect(await screen.findByText("module.network.aws_subnet.private")).toBeInTheDocument();
    expect(screen.queryByText("aws_instance.api")).toBeNull();
    expect(screen.queryByRole("region", { name: "Evidence atoms inspector" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    await waitFor(() => expect(location()).toBe("/cloud-drift?tab=terraform"));
    expect(
      screen.getByText(/Enter a state snapshot scope ID \(state_snapshot:…\)/),
    ).toBeInTheDocument();
  });

  it("explains ambiguous and unresolved scopes and withheld owner candidates", async () => {
    const post = vi.fn(async () =>
      envelope(
        {
          drift_findings: [
            {
              ambiguous_owner_candidates: [{ repo_id: "repository:demo-infra-live" }],
              ambiguous_owner_candidates_withheld_count: 2,
              backend_kind: "s3",
              confidence: 0.5,
              fact_id: "fact:ambiguous",
              outcome: "ambiguous",
            },
          ],
          next_offset: null,
          outcome_groups: [{ count: 1, outcome: "ambiguous" }],
          total_findings_count: 1,
        },
        "terraform_config_state_drift.findings.list",
      ),
    );
    renderDriftPage("/cloud-drift?tab=terraform&tf_scope_id=state_snapshot:s3:demo-shared", {
      post,
    } as unknown as EshuApiClient);

    expect(await screen.findByText("Backend owner is ambiguous")).toBeInTheDocument();
    expect(screen.getByText("not classified")).toBeInTheDocument();
    expect(screen.getByText("repository:demo-infra-live")).toBeInTheDocument();
    expect(screen.getByText("2 more candidates withheld outside your grant")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Inspect evidence (0)" }));
    expect(screen.getByText(/no per-address classification did/)).toBeInTheDocument();
  });

  it("pages by offset and refuses a non-state_snapshot scope without a request", async () => {
    const post = vi.fn(async (_path: string, body: { readonly offset: number }) =>
      envelope({
        drift_findings: [
          {
            address: `aws_s3_bucket.page_${body.offset}`,
            fact_id: `fact:${body.offset}`,
            outcome: "exact",
          },
        ],
        findings_count: 1,
        next_offset: body.offset === 0 ? 50 : null,
        offset: body.offset,
        total_findings_count: 51,
        truncated: body.offset === 0,
      }),
    );
    renderDriftPage(TF_URL, { post } as unknown as EshuApiClient);

    expect(await screen.findByText("aws_s3_bucket.page_0")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("aws_s3_bucket.page_50")).toBeInTheDocument();
    expect(post).toHaveBeenLastCalledWith(
      "/api/v0/terraform/config-state-drift/findings",
      { limit: 50, offset: 50, scope_id: "state_snapshot:s3:demo-prod" },
      expect.objectContaining({ signal: expect.any(AbortSignal) as unknown }),
    );

    const calls = post.mock.calls.length;
    fireEvent.change(screen.getByLabelText("State snapshot scope ID"), {
      target: { value: "aws:123456789012" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load config-state drift" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "must be a Terraform state snapshot",
    );
    expect(post.mock.calls.length).toBe(calls);
  });

  it("shows an honest unavailable state for 501 and 503 answers", async () => {
    const post = vi.fn(async () => {
      throw new EshuApiHttpError(501, {
        code: "unsupported_capability",
        message: "requires reducer-materialized drift facts",
      });
    });
    renderDriftPage(TF_URL, { post } as unknown as EshuApiClient);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Terraform config-vs-state drift is not available from this API profile (HTTP 501). requires reducer-materialized drift facts",
    );
  });

  it("prefills the demo state snapshot scope only when the URL carries none and keeps Reset across tab switches", async () => {
    renderDriftPage("/cloud-drift?tab=terraform", createDemoApiClient(), {
      terraformScopeId: "state_snapshot:s3:demo-prod",
    });
    expect(await screen.findByLabelText("State snapshot scope ID")).toHaveValue(
      "state_snapshot:s3:demo-prod",
    );
    expect(await screen.findByText("aws_instance.api")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(screen.getByLabelText("State snapshot scope ID")).toHaveValue("");

    fireEvent.click(screen.getByRole("tab", { name: "Runtime & unmanaged" }));
    expect(await screen.findByText("Provider-neutral runtime drift")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Terraform config vs state" }));
    expect(await screen.findByLabelText("State snapshot scope ID")).toHaveValue("");
    expect(screen.queryByText("aws_instance.api")).toBeNull();
  });

  it("retries Next after a failed offset page", async () => {
    const post = vi
      .fn()
      .mockResolvedValueOnce(
        envelope({
          drift_findings: [
            { address: "aws_s3_bucket.page_0", fact_id: "fact:0", outcome: "exact" },
          ],
          findings_count: 1,
          next_offset: 50,
          offset: 0,
          total_findings_count: 51,
          truncated: true,
        }),
      )
      .mockRejectedValueOnce(new EshuApiHttpError(503))
      .mockResolvedValueOnce(
        envelope({
          drift_findings: [
            { address: "aws_s3_bucket.page_50", fact_id: "fact:50", outcome: "exact" },
          ],
          findings_count: 1,
          next_offset: null,
          offset: 50,
          total_findings_count: 51,
          truncated: false,
        }),
      );
    renderDriftPage(TF_URL, { post } as unknown as EshuApiClient);

    expect(await screen.findByText("aws_s3_bucket.page_0")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/HTTP 503/);

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("aws_s3_bucket.page_50")).toBeInTheDocument();
    expect(post).toHaveBeenCalledTimes(3);
  });
});

describe("Drift evidence packet tab", () => {
  it("loads the shared scope, clamps max_source_facts to 200, and reports 503", async () => {
    const get = vi
      .fn()
      .mockResolvedValueOnce(
        envelope({
          packet_id: "investigation-evidence-packet:drift:123456789012",
          schema: "investigation_evidence_packet.v2",
        }),
      )
      .mockRejectedValueOnce(new EshuApiHttpError(503));
    renderDriftPage("/cloud-drift?tab=packet&account_id=123456789012&provider=aws", {
      get,
    } as unknown as EshuApiClient);

    expect(
      await screen.findByText("investigation-evidence-packet:drift:123456789012"),
    ).toBeInTheDocument();
    expect(get).toHaveBeenCalledWith(
      "/api/v0/investigations/drift/packet?account_id=123456789012&provider=aws&max_source_facts=50",
      expect.objectContaining({ signal: expect.any(AbortSignal) as unknown }),
    );

    fireEvent.change(screen.getByLabelText("Max source facts"), { target: { value: "900" } });
    fireEvent.click(screen.getByRole("button", { name: "Load drift evidence packet" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Drift evidence packet is temporarily unavailable (HTTP 503); retry shortly.",
    );
    expect(screen.getByLabelText("Max source facts")).toHaveValue(200);
    expect(get.mock.calls[1]?.[0]).toBe(
      "/api/v0/investigations/drift/packet?account_id=123456789012&provider=aws&max_source_facts=200",
    );
  });

  it("shows project_id input for GCP scopes so users can view or clear it", async () => {
    const get = vi.fn().mockResolvedValue(
      envelope({
        packet_id: "investigation-evidence-packet:drift:demo-gcp",
        schema: "investigation_evidence_packet.v2",
      }),
    );
    renderDriftPage("/cloud-drift?tab=packet&provider=gcp&project_id=demo-gcp", {
      get,
    } as unknown as EshuApiClient);

    const projectInput = await screen.findByLabelText("Packet project ID");
    expect(projectInput).toHaveValue("demo-gcp");
    fireEvent.change(projectInput, { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Load drift evidence packet" }));
    expect(
      screen.getByText("Enter a scope or account to load a drift evidence packet."),
    ).toBeInTheDocument();
    expect(get).toHaveBeenCalledTimes(1);
  });
});
