import { demoModel } from "./demoModel";
import { demoWorkspaceCounts } from "../api/demoWorkspaceFixture";

describe("demoModel", () => {
  it("marks fixture-backed snapshot sections as demo, not live", () => {
    expect(Object.values(demoModel.provenance).every((source) => source === "demo")).toBe(true);
    expect(demoModel.runtime.profile).toBe("demo_fixture");
  });

  it("derives runtime workspace counts from the shared synthetic demo fixture set", () => {
    expect(demoModel.runtime.repositories).toBe(demoWorkspaceCounts.repositories);
    expect(demoModel.runtime.workloads).toBe(demoWorkspaceCounts.workloads);
    expect(demoModel.runtime.platforms).toBe(demoWorkspaceCounts.platforms);
    expect(demoModel.runtime.instances).toBe(demoWorkspaceCounts.instances);
  });
});
