import { beforeEach, describe, expect, it } from "vitest";
import { privacy } from "./privacy.svelte";

describe("privacy", () => {
  beforeEach(() => {
    localStorage.clear();
    privacy.setMaskSensitive(true);
  });

  it("applies and stores the choice", () => {
    privacy.setMaskSensitive(false);

    expect(privacy.maskSensitive).toBe(false);
    expect(localStorage.getItem("unison.clipboard.maskSensitive")).toBe("false");
  });
});
