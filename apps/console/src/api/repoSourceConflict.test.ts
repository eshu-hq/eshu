import { describe, expect, it } from "vitest";

import { EshuApiHttpError } from "./client";
import { repoSourceConflict } from "./repoSourceConflict";

describe("repoSourceConflict", () => {
  it("reads the requested and indexed refs from a ref_not_indexed conflict", () => {
    const conflict = repoSourceConflict(
      new EshuApiHttpError(409, {
        code: "ref_not_indexed",
        message: "selected ref is not indexed",
        details: {
          requested_ref: "main",
          requested_ref_head_sha: "def456",
          indexed_ref: "abc123",
        },
      }),
    );

    expect(conflict).toEqual({
      kind: "ref_not_indexed",
      message: "selected ref is not indexed",
      requestedRef: "main",
      requestedRefHeadSha: "def456",
      indexedRef: "abc123",
      selector: "",
      candidates: [],
    });
  });

  it("reads a ref_metadata_unavailable conflict without a head sha", () => {
    const conflict = repoSourceConflict(
      new EshuApiHttpError(409, {
        code: "ref_metadata_unavailable",
        message: "repository branch metadata unavailable; selected ref cannot be verified",
        details: { requested_ref: "main", indexed_ref: "abc123" },
      }),
    );

    expect(conflict?.kind).toBe("ref_metadata_unavailable");
    expect(conflict?.requestedRef).toBe("main");
    expect(conflict?.requestedRefHeadSha).toBe("");
    expect(conflict?.indexedRef).toBe("abc123");
  });

  it("maps the ambiguous code to an ambiguous repository selector with its candidates", () => {
    const conflict = repoSourceConflict(
      new EshuApiHttpError(409, {
        code: "ambiguous",
        message: 'repository selector "shared" matched multiple repositories',
        details: {
          status: "ambiguous",
          selector: "shared",
          candidates: [
            { repo_id: "repository:r_a", repo_name: "shared" },
            { repo_id: "repository:r_b" },
            { repo_name: "no id" },
            "not an object",
          ],
        },
      }),
    );

    expect(conflict?.kind).toBe("ambiguous_repository_selector");
    expect(conflict?.selector).toBe("shared");
    expect(conflict?.candidates).toEqual([
      { repoId: "repository:r_a", repoName: "shared" },
      { repoId: "repository:r_b", repoName: "" },
    ]);
    expect(conflict?.requestedRef).toBe("");
    expect(conflict?.indexedRef).toBe("");
  });

  it("keeps an unrecognized or bare 409 as an unknown conflict", () => {
    expect(
      repoSourceConflict(new EshuApiHttpError(409, { code: "snapshot_conflict", message: "x" }))
        ?.kind,
    ).toBe("unknown");
    const bare = repoSourceConflict(new EshuApiHttpError(409));
    expect(bare?.kind).toBe("unknown");
    expect(bare?.message).toBe("");
  });

  it("ignores malformed detail values instead of rendering them", () => {
    const conflict = repoSourceConflict(
      new EshuApiHttpError(409, {
        code: "ref_not_indexed",
        message: "selected ref is not indexed",
        details: { requested_ref: 7, indexed_ref: null, candidates: "nope" },
      }),
    );

    expect(conflict?.requestedRef).toBe("");
    expect(conflict?.indexedRef).toBe("");
    expect(conflict?.candidates).toEqual([]);
  });

  it("returns null for anything that is not an HTTP 409", () => {
    expect(
      repoSourceConflict(new EshuApiHttpError(500, { code: "ref_not_indexed", message: "x" })),
    ).toBeNull();
    expect(repoSourceConflict(new Error("ref_not_indexed 409"))).toBeNull();
    expect(repoSourceConflict(null)).toBeNull();
  });
});
