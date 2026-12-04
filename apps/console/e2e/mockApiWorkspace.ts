// mockApiWorkspace.ts - Story responses for the three /workspace/:kind/:id
// checks. The entity IDs are used by those checks only, and each display name
// differs from its ID so a heading can only come from the loaded story.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";

function serviceStory(serviceName: string): unknown {
  return {
    service_identity: { repo_name: serviceName, service_name: serviceName },
    story: `Workload ${serviceName} is defined in repository ${serviceName}.`,
    story_sections: [{ summary: "1 deployment lane", title: "deployment" }],
    deployment_lanes: [
      {
        environments: ["prod-us-east-1"],
        lane_type: "k8s_gitops",
        resolved_ids: ["rel:k8s"],
        source_repositories: ["infra-config"],
      },
    ],
    upstream_dependencies: [
      { evidence_count: 2, relationship_type: "DEPENDS_ON", target: "ledger-service" },
    ],
  };
}

const stories: Readonly<Record<string, unknown>> = {
  "/api/v0/services/checkout-api/story": serviceStory("checkout-api-service"),
  "/api/v0/services/Deployment-checkout/story": serviceStory("checkout-worker-service"),
  "/api/v0/repositories/checkout-source/story": {
    story: "Repository checkout-source-repo contains indexed files.",
    story_sections: [{ summary: "42 indexed files", title: "codebase" }],
    subject: { id: "checkout-source", name: "checkout-source-repo", type: "repository" },
  },
};

// handleWorkspaceStoryRoute fulfills a workspace story request and returns
// true, or returns false so the other handlers can take it.
export async function handleWorkspaceStoryRoute(
  route: Route,
  path: string,
  method: string,
): Promise<boolean> {
  const story = method === "GET" ? stories[path] : undefined;
  if (story === undefined) return false;
  await route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(envelope(story, "workspace.story")),
  });
  return true;
}
