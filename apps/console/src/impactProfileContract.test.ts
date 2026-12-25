import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { gunzipSync } from "node:zlib";

import { describe, expect, it } from "vitest";

// The console sends profile=comprehensive for possibly_affected reads and
// expects detection_profile echoed on both impact routes. Pin that the Go
// OpenAPI snapshot still declares those names so a rename fails here, not
// silently in the browser.
function repoOpenAPISpec(): Record<string, unknown> {
  const root = process.cwd().endsWith("apps/console")
    ? resolve(process.cwd(), "../..")
    : process.cwd();
  const gz = readFileSync(
    resolve(root, "go/internal/apicontract/openapispec/openapi.generated.json.gz"),
  );
  return JSON.parse(gunzipSync(gz).toString("utf8")) as Record<string, unknown>;
}

describe("impact profile OpenAPI contract", () => {
  it("declares profile, possibly_affected, and the detection_profile echo on the findings route", () => {
    const spec = repoOpenAPISpec();
    const paths = spec.paths as Record<
      string,
      {
        get?: {
          parameters?: Array<{ name?: string; in?: string; schema?: { enum?: string[] } }>;
          responses?: Record<
            string,
            {
              content?: Record<
                string,
                { schema?: { properties?: Record<string, { enum?: string[] }> } }
              >;
            }
          >;
        };
      }
    >;
    const findingsGet = paths["/api/v0/supply-chain/impact/findings"]?.get;
    expect(findingsGet).toBeDefined();

    const profileParam = findingsGet?.parameters?.find(
      (p) => p.name === "profile" && p.in === "query",
    );
    expect(profileParam?.schema?.enum).toEqual(["precise", "comprehensive"]);

    const statusParam = findingsGet?.parameters?.find(
      (p) => p.name === "impact_status" && p.in === "query",
    );
    expect(statusParam?.schema?.enum).toContain("possibly_affected");

    const responseProps =
      findingsGet?.responses?.["200"]?.content?.["application/json"]?.schema?.properties;
    expect(responseProps?.detection_profile?.enum).toEqual(["precise", "comprehensive"]);
  });
});
