import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import {
  ClipItemSchema,
  FetchHistoryItemResponseSchema,
  GetSettingsResponseSchema,
  HistoryItemSchema,
  Kind,
  ListHistoryResponseSchema,
} from "../api/gen/unison/local/v1/local_pb";

const mocks = vi.hoisted(() => ({
  listHistory: vi.fn(),
  getSettings: vi.fn(),
  fetchHistoryItem: vi.fn(),
  invoke: vi.fn(),
  daemon: {
    connected: true,
    deviceID: "this-device",
    devices: [] as Array<{ deviceId: string; name: string; online: boolean; revoked: boolean }>,
  },
}));

vi.mock("../api/client", () => ({
  client: {
    listHistory: mocks.listHistory,
    getSettings: mocks.getSettings,
    fetchHistoryItem: mocks.fetchHistoryItem,
  },
}));

vi.mock("../daemon.svelte", () => ({ daemon: mocks.daemon }));

vi.mock("../thumbnails", () => ({
  loadThumbnail: vi.fn().mockResolvedValue(null),
}));

vi.mock("../platform", () => ({
  isMac: () => true,
  isWindows: () => false,
  isLinux: () => false,
}));

vi.mock("@tauri-apps/api/core", () => ({ invoke: mocks.invoke }));

import { history } from "../history.svelte";
import History from "./History.svelte";

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe(): void {}
      unobserve(): void {}
      disconnect(): void {}
    },
  );
  mocks.daemon.connected = true;
  mocks.daemon.devices = [];
  mocks.getSettings.mockResolvedValue(create(GetSettingsResponseSchema, {}));
  mocks.invoke.mockImplementation((command: string) =>
    Promise.resolve(command === "drag_staging_dir" ? "/staging/image-1" : undefined),
  );
  history.items = [];
  history.kind = Kind.UNSPECIFIED;
  history.origin = "";
  history.loading = false;
  history.error = null;
  history.notice = null;
  history.downloadsDir = "";
  history.downloading = [];
  history.held = [];
});

afterEach(() => {
  vi.unstubAllGlobals();
  history.items = [];
});

describe("history drag out", () => {
  it("stages a row and starts a native drag", async () => {
    mocks.listHistory.mockResolvedValue(
      create(ListHistoryResponseSchema, { items: [imageHistory("image-1")] }),
    );
    mocks.fetchHistoryItem.mockResolvedValue(
      create(FetchHistoryItemResponseSchema, { files: ["/staging/clip.png"] }),
    );
    const { container } = render(History);
    const thumb = await screen.findByRole("button", { name: "Show the image" });
    const region = container.querySelector<HTMLElement>(".drag-region");
    expect(region).not.toBeNull();

    await fireEvent.pointerDown(region!, { button: 0, clientX: 10, clientY: 10, pointerId: 1 });
    await fireEvent.pointerMove(region!, { clientX: 30, clientY: 10, pointerId: 1 });
    await vi.waitFor(() =>
      expect(mocks.invoke).toHaveBeenCalledWith("start_file_drag", {
        paths: ["/staging/clip.png"],
      }),
    );
    await fireEvent.pointerUp(region!, { pointerId: 1 });
    await fireEvent.click(thumb, { detail: 1 });
    await tick();

    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("opens the preview on a plain click", async () => {
    mocks.listHistory.mockResolvedValue(
      create(ListHistoryResponseSchema, { items: [imageHistory("image-1")] }),
    );
    render(History);

    await fireEvent.click(await screen.findByRole("button", { name: "Show the image" }));

    expect(screen.getByRole("dialog", { name: "Image preview" })).toBeTruthy();
    expect(mocks.invoke).not.toHaveBeenCalledWith("drag_staging_dir", expect.anything());
  });

  it("moves through the images of the feed with the arrow keys", async () => {
    mocks.listHistory.mockResolvedValue(
      create(ListHistoryResponseSchema, {
        items: [imageHistory("image-1"), imageHistory("image-2")],
      }),
    );
    render(History);
    const thumbs = await screen.findAllByRole("button", { name: "Show the image" });

    await fireEvent.click(thumbs[0]);
    expect(screen.getByText("1 / 2")).toBeTruthy();

    await fireEvent.keyDown(window, { key: "ArrowRight" });
    expect(screen.getByText("2 / 2")).toBeTruthy();

    await fireEvent.click(screen.getByRole("button", { name: "Previous image" }));
    expect(screen.getByText("1 / 2")).toBeTruthy();
  });

  it("drags the image out of the preview", async () => {
    mocks.listHistory.mockResolvedValue(
      create(ListHistoryResponseSchema, { items: [imageHistory("image-1")] }),
    );
    mocks.fetchHistoryItem.mockResolvedValue(
      create(FetchHistoryItemResponseSchema, { files: ["/staging/clip.png"] }),
    );
    const { container } = render(History);
    await fireEvent.click(await screen.findByRole("button", { name: "Show the image" }));
    const content = container.querySelector<HTMLElement>(".content");
    expect(content).not.toBeNull();

    await fireEvent.pointerDown(content!, { button: 0, clientX: 10, clientY: 10, pointerId: 1 });
    await fireEvent.pointerMove(content!, { clientX: 30, clientY: 10, pointerId: 1 });

    await vi.waitFor(() =>
      expect(mocks.invoke).toHaveBeenCalledWith("start_file_drag", {
        paths: ["/staging/clip.png"],
      }),
    );
  });

  it("does not drag a text item", async () => {
    mocks.listHistory.mockResolvedValue(
      create(ListHistoryResponseSchema, { items: [textHistory("text-1", "hello world")] }),
    );
    const { container } = render(History);
    await screen.findByText("hello world");
    const region = container.querySelector<HTMLElement>(".drag-region");
    expect(region).not.toBeNull();

    await fireEvent.pointerDown(region!, { button: 0, clientX: 10, clientY: 10, pointerId: 1 });
    await fireEvent.pointerMove(region!, { clientX: 30, clientY: 10, pointerId: 1 });
    await tick();

    expect(mocks.invoke).not.toHaveBeenCalledWith("drag_staging_dir", expect.anything());
  });

  it("reports a failed staging in the notice", async () => {
    mocks.listHistory.mockResolvedValue(
      create(ListHistoryResponseSchema, { items: [imageHistory("image-1")] }),
    );
    mocks.fetchHistoryItem.mockRejectedValue("no content");
    const { container } = render(History);
    await screen.findByRole("button", { name: "Show the image" });
    const region = container.querySelector<HTMLElement>(".drag-region");

    await fireEvent.pointerDown(region!, { button: 0, clientX: 10, clientY: 10, pointerId: 1 });
    await fireEvent.pointerMove(region!, { clientX: 30, clientY: 10, pointerId: 1 });

    expect(await screen.findByText("The item could not be dragged out.")).toBeTruthy();
  });
});

/** imageHistory returns a complete image item. */
function imageHistory(id: string) {
  return create(HistoryItemSchema, {
    complete: true,
    item: create(ClipItemSchema, {
      id,
      kind: Kind.IMAGE,
      createdAtUnixMs: 1n,
      representations: [{ mimeType: "image/png", size: 128n }],
    }),
  });
}

/** textHistory returns a complete text item. */
function textHistory(id: string, text: string) {
  return create(HistoryItemSchema, {
    complete: true,
    item: create(ClipItemSchema, {
      id,
      kind: Kind.TEXT,
      createdAtUnixMs: 1n,
      representations: [
        {
          mimeType: "text/plain",
          size: BigInt(text.length),
          inlineBytes: new TextEncoder().encode(text),
        },
      ],
    }),
  });
}
