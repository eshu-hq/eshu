import { describe, expect, it } from "vitest";

import {
  formatExposureLabel,
  formatImpactStatus,
  formatPackageDisplayName,
  isSyntheticWorkloadId,
} from "./vulnTabState";

describe("vulnTabState presentation helpers", () => {
  it("keeps warn urgency for unknown exposure states and classifies Python/Go/JS tokens", () => {
    expect(formatExposureLabel("package_api_call")).toEqual({
      label: "Called in code",
      tone: "crit",
    });
    expect(formatExposureLabel("python_parser_call")).toEqual({
      label: "Called in code",
      tone: "crit",
    });
    expect(formatExposureLabel("package_import_reachable")).toEqual({
      label: "Imported in code",
      tone: "warn",
    });
    expect(formatExposureLabel("package_api_unknown")).toEqual({
      label: "Usage unknown",
      tone: "warn",
    });
    expect(formatExposureLabel("package_api_missing_evidence")).toEqual({
      label: "Usage unknown",
      tone: "warn",
    });
    expect(formatExposureLabel("unknown")).toEqual({
      label: "Usage unknown",
      tone: "warn",
    });
    expect(formatExposureLabel("unverified_runtime")).toEqual({
      label: "Usage unknown",
      tone: "warn",
    });
    expect(formatExposureLabel("not_called")).toEqual({
      label: "Not called",
      tone: "teal",
    });
    expect(formatExposureLabel("not_reachable")).toEqual({
      label: "Not reachable",
      tone: "teal",
    });
    expect(formatExposureLabel("")).toBeNull();
    expect(formatExposureLabel(null)).toBeNull();
  });

  it("translates impact_status tokens into plain-English labels", () => {
    expect(formatImpactStatus("affected_exact")).toEqual({ label: "Vulnerable", tone: "crit" });
    expect(formatImpactStatus("affected_derived")).toEqual({
      label: "Likely vulnerable",
      tone: "warn",
    });
    expect(formatImpactStatus("not_affected_known_fixed")).toEqual({
      label: "Patched",
      tone: "teal",
    });
  });

  it("decodes scoped purls and strips registry prefixes safely", () => {
    expect(formatPackageDisplayName("npm://registry.npmjs.org/axios")).toBe("axios");
    expect(formatPackageDisplayName("npm://registry.npmjs.org/@scope/pkg")).toBe("@scope/pkg");
    expect(formatPackageDisplayName("pkg:npm/%40babel/core")).toBe("@babel/core");
    expect(formatPackageDisplayName("pkg:npm/%ZZbad")).toBe("%ZZbad");
  });

  it("identifies synthetic workload and repository identifiers", () => {
    expect(isSyntheticWorkloadId("workload:repository:r_bb00046d")).toBe(true);
    expect(isSyntheticWorkloadId("repository:r_12345")).toBe(true);
    expect(isSyntheticWorkloadId("")).toBe(true);
    expect(isSyntheticWorkloadId(null)).toBe(true);
    expect(isSyntheticWorkloadId("checkout-service")).toBe(false);
  });
});
