import { describe, expect, it } from "vitest";
import { fireEvent, render, screen } from "@testing-library/svelte";
import SensitiveText from "./SensitiveText.svelte";

describe("SensitiveText", () => {
  it("hides a secret behind a spoiler", () => {
    render(SensitiveText, { props: { text: "token=hunter2", enabled: true } });

    expect(screen.queryByText(/hunter2/)).toBeNull();
    expect(screen.getByRole("button", { name: "Show confidential value" })).toBeTruthy();
  });

  it("shows the secret after a click and hides it again", async () => {
    render(SensitiveText, { props: { text: "token=hunter2", enabled: true } });

    await fireEvent.click(screen.getByRole("button", { name: "Show confidential value" }));
    expect(screen.getByRole("button", { name: "Hide confidential value" }).textContent).toBe(
      "hunter2",
    );

    await fireEvent.click(screen.getByRole("button", { name: "Hide confidential value" }));
    expect(screen.queryByText(/hunter2/)).toBeNull();
  });

  it("shows the text as it is when the hiding is off", () => {
    render(SensitiveText, { props: { text: "token=hunter2", enabled: false } });

    expect(screen.getByText("token=hunter2")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });
});
