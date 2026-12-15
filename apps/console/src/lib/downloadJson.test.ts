import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { downloadJsonFile } from "./downloadJson";

describe("downloadJsonFile", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("creates a blob download link and revokes the object URL after 2s", () => {
    const createUrl = vi.fn(() => "blob:test-url");
    const revokeUrl = vi.fn();
    const origCreate = URL.createObjectURL;
    const origRevoke = URL.revokeObjectURL;
    URL.createObjectURL = createUrl;
    URL.revokeObjectURL = revokeUrl;
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});

    try {
      downloadJsonFile("bundle.json", { ok: true });
      expect(createUrl).toHaveBeenCalledTimes(1);
      expect(clickSpy).toHaveBeenCalledTimes(1);
      expect(revokeUrl).not.toHaveBeenCalled();

      vi.advanceTimersByTime(2000);
      expect(revokeUrl).toHaveBeenCalledWith("blob:test-url");
    } finally {
      URL.createObjectURL = origCreate;
      URL.revokeObjectURL = origRevoke;
    }
  });
});
