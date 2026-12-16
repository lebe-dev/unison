import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import {
  DeviceSchema,
  GetStatusResponseSchema,
  ListTransfersResponseSchema,
  SendFilesResponseSchema,
} from "../api/gen/unison/local/v1/local_pb";
import { client } from "../api/client";
import { daemon } from "../daemon.svelte";
import { shareRecipientsKey } from "../fileShareRecipients";
import { transfers } from "../transfers.svelte";
import Transfers from "./Transfers.svelte";

vi.mock("../api/client", () => ({
  client: {
    listTransfers: vi.fn(),
    sendFiles: vi.fn(),
    cancelTransfer: vi.fn(),
    acceptTransfer: vi.fn(),
    rejectTransfer: vi.fn(),
  },
}));

const listTransfers = vi.mocked(client.listTransfers);
const sendFiles = vi.mocked(client.sendFiles);

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  daemon.stop();
  daemon.status = create(GetStatusResponseSchema, {
    running: true,
    deviceId: "self",
    deviceName: "This Mac",
    devices: [
      create(DeviceSchema, { deviceId: "a", name: "Laptop", online: true }),
      create(DeviceSchema, { deviceId: "b", name: "Phone", online: false }),
    ],
  });
  daemon.error = null;
  transfers.stop();
  transfers.clearDraft();
  transfers.transfers = [];
  transfers.error = null;
  transfers.notice = null;
  listTransfers.mockResolvedValue(create(ListTransfersResponseSchema, {}));
  sendFiles.mockResolvedValue(create(SendFilesResponseSchema, {}));
});

afterEach(() => {
  daemon.stop();
  transfers.clearDraft();
  localStorage.clear();
});

describe("transfers share picker", () => {
  it("enables Send only for a checked online recipient and sends only that device", async () => {
    const key = shareRecipientsKey("self");
    localStorage.setItem(key, JSON.stringify(["b"]));
    transfers.offer(["/tmp/a.bin"]);

    const { container } = render(Transfers);

    const checkboxes = screen.getAllByRole<HTMLInputElement>("checkbox");
    expect(checkboxes).toHaveLength(1);
    expect(checkboxes[0].checked).toBe(false);
    const send = screen.getByRole<HTMLButtonElement>("button", { name: "Send" });
    expect(send.disabled).toBe(true);

    await fireEvent.click(checkboxes[0]);
    expect(send.disabled).toBe(false);
    await fireEvent.click(send);

    await waitFor(() =>
      expect(sendFiles).toHaveBeenCalledWith(
        expect.objectContaining({ paths: ["/tmp/a.bin"], deviceIds: ["a"] }),
      ),
    );
    expect(localStorage.getItem(key)).toBe(JSON.stringify(["a", "b"]));
    await waitFor(() => expect(container.querySelector(".targets")).toBeNull());
  });
});
