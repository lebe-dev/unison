import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  invoke: vi.fn(),
  writeClipboard: vi.fn(),
  save: vi.fn(),
  showInFolder: vi.fn(),
}));

vi.mock("@tauri-apps/api/core", () => ({ invoke: mocks.invoke }));
vi.mock("@tauri-apps/plugin-clipboard-manager", () => ({ writeText: mocks.writeClipboard }));
vi.mock("@tauri-apps/plugin-dialog", () => ({ save: mocks.save }));
vi.mock("./files", () => ({ showInFolder: mocks.showInFolder }));

import { copyText, recordFailure, shareLog } from "./journalIO";

const originalClipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");

beforeEach(() => {
  vi.clearAllMocks();
  mocks.invoke.mockResolvedValue(undefined);
  mocks.writeClipboard.mockResolvedValue(undefined);
  mocks.showInFolder.mockResolvedValue(undefined);
});

afterEach(() => {
  if (originalClipboard) {
    Object.defineProperty(navigator, "clipboard", originalClipboard);
  } else {
    Reflect.deleteProperty(navigator, "clipboard");
  }
});

describe("copying the log", () => {
  it("uses the clipboard plugin when it works", async () => {
    await copyText("the export");

    expect(mocks.writeClipboard).toHaveBeenCalledWith("the export");
  });

  it("falls back to the browser clipboard when the plugin is refused", async () => {
    mocks.writeClipboard.mockRejectedValueOnce(new Error("permission denied"));
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    await copyText("the export");

    expect(writeText).toHaveBeenCalledWith("the export");
  });

  it("reports the failure when no clipboard is available", async () => {
    mocks.writeClipboard.mockRejectedValue(new Error("permission denied"));
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });

    await expect(copyText("the export")).rejects.toThrow("permission denied");
  });
});

describe("sharing the log", () => {
  it("opens the share sheet with the export file", async () => {
    const log = { name: "unison-log-1.log", path: "/tmp/unison-log-1.log" };

    await shareLog(log);

    expect(mocks.invoke).toHaveBeenCalledWith("journal_share", { path: log.path });
    expect(mocks.save).not.toHaveBeenCalled();
    expect(mocks.showInFolder).not.toHaveBeenCalled();
  });

  it("saves the file and reveals it when the share sheet is unavailable", async () => {
    const log = { name: "unison-log-1.log", path: "/tmp/unison-log-1.log" };
    mocks.invoke.mockImplementation((command: string) => {
      if (command === "journal_share") {
        return Promise.reject(new Error("no share sheet"));
      }
      return Promise.resolve(undefined);
    });
    mocks.save.mockResolvedValue("/Users/me/Downloads/unison-log-1.log");

    await shareLog(log);

    expect(mocks.save).toHaveBeenCalledWith({
      defaultPath: log.name,
      filters: [{ name: "Log", extensions: ["log"] }],
    });
    expect(mocks.invoke).toHaveBeenCalledWith("journal_save", {
      source: log.path,
      target: "/Users/me/Downloads/unison-log-1.log",
    });
    expect(mocks.showInFolder).toHaveBeenCalledWith(["/Users/me/Downloads/unison-log-1.log"]);
  });

  it("writes nothing when the save dialog is closed", async () => {
    const log = { name: "unison-log-1.log", path: "/tmp/unison-log-1.log" };
    mocks.invoke.mockRejectedValueOnce(new Error("no share sheet"));
    mocks.save.mockResolvedValue(null);

    await shareLog(log);

    expect(mocks.invoke).toHaveBeenCalledTimes(1);
    expect(mocks.showInFolder).not.toHaveBeenCalled();
  });
});

describe("recording failures", () => {
  it("logs the failure and never rejects the caller", async () => {
    mocks.invoke.mockRejectedValue(new Error("the shell is gone"));

    expect(() => recordFailure("copy failed")).not.toThrow();
    expect(mocks.invoke).toHaveBeenCalledWith("journal_record", {
      level: "ERROR",
      message: "copy failed",
    });
    await Promise.resolve();
  });
});
