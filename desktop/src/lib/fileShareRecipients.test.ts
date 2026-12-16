import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import {
  DeviceSchema,
  GetStatusResponseSchema,
  SendFilesResponseSchema,
  type Device,
  type GetStatusResponse,
  type SendFilesResponse,
} from "./api/gen/unison/local/v1/local_pb";
import { client } from "./api/client";
import { daemon } from "./daemon.svelte";
import { daemonStatus } from "./daemonStatus";
import { forgetShareRecipient, shareRecipientsKey } from "./fileShareRecipients";
import { transfers } from "./transfers.svelte";

vi.mock("./api/client", () => ({
  client: {
    getStatus: vi.fn(),
    sendFiles: vi.fn(),
  },
}));

vi.mock("./daemonStatus", () => ({
  daemonStatus: vi.fn(),
  installDaemon: vi.fn(),
}));

vi.mock("./tray", () => ({
  updateTray: vi.fn().mockResolvedValue(undefined),
}));

const getStatus = vi.mocked(client.getStatus);
const sendFiles = vi.mocked(client.sendFiles);
const readDaemonStatus = vi.mocked(daemonStatus);

const KEY = shareRecipientsKey("self");

function device(
  deviceId: string,
  fields: { online?: boolean; revoked?: boolean; name?: string } = {},
): Device {
  return create(DeviceSchema, {
    deviceId,
    name: fields.name ?? deviceId.toUpperCase(),
    online: fields.online ?? true,
    revoked: fields.revoked ?? false,
  });
}

function status(
  devices: Device[],
  fields: { deviceId?: string; running?: boolean } = {},
): GetStatusResponse {
  return create(GetStatusResponseSchema, {
    running: fields.running ?? true,
    deviceId: fields.deviceId ?? "self",
    devices,
  });
}

function seed(ids: string[], localDeviceId = "self"): void {
  localStorage.setItem(shareRecipientsKey(localDeviceId), JSON.stringify(ids));
}

function stored(localDeviceId = "self"): string | null {
  return localStorage.getItem(shareRecipientsKey(localDeviceId));
}

function savedIds(localDeviceId = "self"): string[] | null {
  const raw = stored(localDeviceId);
  return raw === null ? null : (JSON.parse(raw) as string[]);
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((done, fail) => {
    resolve = done;
    reject = fail;
  });
  return { promise, resolve, reject };
}

function okSend(): SendFilesResponse {
  return create(SendFilesResponseSchema, { transfers: [] });
}

beforeEach(() => {
  localStorage.clear();
  vi.clearAllMocks();
  daemon.stop();
  daemon.status = null;
  daemon.error = null;
  daemon.connecting = false;
  daemon.startup = { state: "offline", reason: null, install: "off" };
  daemon.installing = false;
  daemon.installError = null;
  daemon.peerIncompatible = null;
  transfers.stop();
  transfers.clearDraft();
  transfers.transfers = [];
  transfers.error = null;
  transfers.notice = null;
  getStatus.mockReset();
  getStatus.mockResolvedValue(status([device("a"), device("b")]));
  sendFiles.mockReset();
  sendFiles.mockResolvedValue(okSend());
  readDaemonStatus.mockReset();
  readDaemonStatus.mockResolvedValue({ state: "offline", reason: null, install: "off" });
});

afterEach(() => {
  vi.restoreAllMocks();
  daemon.stop();
  transfers.clearDraft();
  localStorage.clear();
});

describe("restore file share recipients", () => {
  it("checks every online paired non-revoked device on the first share", () => {
    daemon.status = status([
      device("a"),
      device("b", { online: false }),
      device("c", { revoked: true }),
    ]);

    transfers.offer(["/tmp/a.bin"]);

    expect(transfers.picked).toEqual(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["a"]);
    expect(stored()).toBeNull();
  });

  it("restores the saved selection after reopening the app", () => {
    seed(["b"]);
    daemon.status = status([device("a"), device("b", { name: "Renamed" })]);

    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["b"]);

    transfers.clearDraft();
    transfers.offer(["/tmp/b.bin"]);
    expect(transfers.targets).toEqual(["b"]);
  });

  it("keys the saved selection by the local device ID", () => {
    seed(["b"], "another-local-device");

    daemon.status = status([device("a"), device("b")], { deviceId: "self" });
    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);
    expect(stored("another-local-device")).toBe(JSON.stringify(["b"]));
    expect(stored("self")).toBeNull();

    daemon.status = status([device("a"), device("b")], { deviceId: "another-local-device" });
    transfers.clearDraft();
    transfers.offer(["/tmp/b.bin"]);
    expect(transfers.targets).toEqual(["b"]);
  });

  it("restores recipient IDs after device names change", () => {
    seed(["b"]);
    daemon.status = status([
      device("a", { name: "Old name of B" }),
      device("b", { name: "New name of B" }),
    ]);

    transfers.offer(["/tmp/a.bin"]);

    expect(transfers.targets).toEqual(["b"]);
  });

  it("keeps a saved empty set distinct from an absent record", () => {
    seed([]);
    daemon.status = status([device("a"), device("b")]);

    transfers.offer(["/tmp/a.bin"]);

    expect(transfers.targets).toEqual([]);
    expect(savedIds()).toEqual([]);
  });

  it("falls back to first-share defaults for malformed and unreadable storage", () => {
    localStorage.setItem(KEY, "{not json");
    daemon.status = status([device("a"), device("b")]);

    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);

    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("storage unavailable");
    });
    transfers.clearDraft();
    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);
  });

  it("waits for the first usable status when a share starts the app", async () => {
    seed(["b"]);
    daemon.status = null;
    transfers.offer(["/tmp/shared.bin"]);

    expect(transfers.picked).toEqual(["/tmp/shared.bin"]);
    expect(transfers.targets).toEqual([]);

    getStatus.mockResolvedValue(status([device("a"), device("b")]));
    await daemon.refresh();

    expect(transfers.targets).toEqual(["b"]);
  });

  it("initializes a pending draft when a usable status is assigned", () => {
    daemon.status = null;
    transfers.offer(["/tmp/shared.bin"]);
    expect(transfers.targets).toEqual([]);

    daemon.status = status([device("a"), device("b")]);

    expect(transfers.targets).toEqual(["a", "b"]);
  });

  it("uses first-share defaults when a share starts before status", async () => {
    daemon.status = null;
    transfers.offer(["/tmp/shared.bin"]);
    expect(transfers.targets).toEqual([]);

    getStatus.mockResolvedValue(status([device("a"), device("b", { online: false })]));
    await daemon.refresh();

    expect(transfers.targets).toEqual(["a"]);
    expect(stored()).toBeNull();
  });

  it("initializes only the latest pending draft after a replacement offer", async () => {
    daemon.status = null;
    transfers.offer(["/tmp/old.bin"]);
    transfers.offer(["/tmp/new.bin"]);

    getStatus.mockResolvedValue(status([device("a"), device("b")]));
    await daemon.refresh();

    expect(transfers.picked).toEqual(["/tmp/new.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);
  });

  it("retains saved offline recipients when restoring a new draft", () => {
    seed(["a", "b"]);
    daemon.status = status([device("a"), device("b", { online: false })]);

    transfers.offer(["/tmp/a.bin"]);

    expect(transfers.targets).toEqual(["a", "b"]);
  });
});

describe("save file share recipients on Send", () => {
  it("saves the checked selection before dispatching and clears the draft", async () => {
    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/a.bin"]);
    transfers.toggleTarget("b");

    await transfers.sendDraft();

    expect(sendFiles).toHaveBeenCalledWith(
      expect.objectContaining({ paths: ["/tmp/a.bin"], deviceIds: ["a"] }),
    );
    expect(savedIds()).toEqual(["a"]);
    expect(transfers.picked).toEqual([]);
    expect(transfers.targets).toEqual([]);

    transfers.offer(["/tmp/b.bin"]);
    expect(transfers.targets).toEqual(["a"]);
  });

  it("keeps the saved selection and the draft when the send fails", async () => {
    seed(["b"]);
    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/a.bin"]);
    transfers.toggleTarget("b");
    transfers.toggleTarget("a");
    sendFiles.mockRejectedValue(new Error("offline"));

    await transfers.sendDraft();

    expect(sendFiles).toHaveBeenCalledWith(
      expect.objectContaining({ paths: ["/tmp/a.bin"], deviceIds: ["a"] }),
    );
    expect(savedIds()).toEqual(["a"]);
    expect(transfers.picked).toEqual(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["a"]);
    expect(transfers.notice?.kind).toBe("error");
  });

  it("does not overwrite the confirmed selection on Clear or replacement", () => {
    seed(["a"]);
    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/a.bin"]);
    transfers.toggleTarget("b");
    expect(transfers.targets).toEqual(["a", "b"]);

    transfers.clearDraft();
    expect(savedIds()).toEqual(["a"]);

    transfers.offer(["/tmp/b.bin"]);
    expect(transfers.targets).toEqual(["a"]);
    transfers.toggleTarget("b");
    transfers.offer(["/tmp/c.bin"]);

    expect(savedIds()).toEqual(["a"]);
    expect(transfers.picked).toEqual(["/tmp/c.bin"]);
    expect(transfers.targets).toEqual(["a"]);
  });

  it("does not call the daemon or save without a checked online recipient", async () => {
    seed(["b"]);
    daemon.status = status([device("a"), device("b", { online: false })]);
    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["b"]);
    expect(transfers.eligibleTargets).toEqual([]);

    await transfers.sendDraft();

    expect(sendFiles).not.toHaveBeenCalled();
    expect(savedIds()).toEqual(["b"]);
    expect(transfers.picked).toEqual(["/tmp/a.bin"]);
  });

  it("sends only checked online devices and keeps checked offline recipients", async () => {
    seed(["a", "b"]);
    daemon.status = status([device("a"), device("b", { online: false })]);
    transfers.offer(["/tmp/a.bin"]);

    await transfers.sendDraft();

    expect(sendFiles).toHaveBeenCalledWith(
      expect.objectContaining({ paths: ["/tmp/a.bin"], deviceIds: ["a"] }),
    );
    expect(savedIds()).toEqual(["a", "b"]);

    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/b.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);
  });

  it("still sends when writing the preference fails", async () => {
    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/a.bin"]);
    transfers.toggleTarget("b");
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota exceeded");
    });

    await transfers.sendDraft();

    expect(sendFiles).toHaveBeenCalledWith(
      expect.objectContaining({ paths: ["/tmp/a.bin"], deviceIds: ["a"] }),
    );
    expect(transfers.picked).toEqual([]);
  });

  it("does not reintroduce a removed ID during an overlapping send", async () => {
    seed(["a", "b"]);
    daemon.status = status([device("a"), device("b")]);
    const pendingSend = deferred<SendFilesResponse>();
    sendFiles.mockReturnValue(pendingSend.promise);
    transfers.offer(["/tmp/a.bin"]);

    const sending = transfers.sendDraft();
    expect(savedIds()).toEqual(["a", "b"]);

    getStatus.mockResolvedValue(status([device("a")]));
    await daemon.refresh();
    expect(savedIds()).toEqual(["a"]);
    expect(transfers.targets).toEqual(["a"]);

    pendingSend.resolve(okSend());
    await sending;

    expect(savedIds()).toEqual(["a"]);
    expect(transfers.targets).toEqual([]);
    expect(sendFiles).toHaveBeenCalledWith(expect.objectContaining({ deviceIds: ["a", "b"] }));
  });

  it("does not clear a replacement draft when an older send succeeds", async () => {
    seed(["a"]);
    daemon.status = status([device("a"), device("b")]);
    const pendingSend = deferred<SendFilesResponse>();
    sendFiles.mockReturnValue(pendingSend.promise);
    transfers.offer(["/tmp/old.bin"]);

    const sending = transfers.sendDraft();
    transfers.offer(["/tmp/new.bin"]);
    transfers.toggleTarget("b");

    pendingSend.resolve(okSend());
    await sending;

    expect(transfers.picked).toEqual(["/tmp/new.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);
  });

  it("leaves the preference alone on direct tray or history sends", async () => {
    seed(["a"]);
    daemon.status = status([device("a"), device("b")]);

    await transfers.send(["/tmp/direct.bin"], ["b"]);

    expect(sendFiles).toHaveBeenCalledWith(
      expect.objectContaining({ paths: ["/tmp/direct.bin"], deviceIds: ["b"] }),
    );
    expect(savedIds()).toEqual(["a"]);
    expect(transfers.picked).toEqual([]);
    expect(transfers.targets).toEqual([]);

    localStorage.removeItem(KEY);
    await transfers.send(["/tmp/direct.bin"], ["b"]);
    expect(stored()).toBeNull();
  });
});

describe("prune removed file share recipients", () => {
  it("prunes saved and active draft IDs when status reports a removal", async () => {
    seed(["a", "b"]);
    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);

    getStatus.mockResolvedValue(status([device("a"), device("b", { revoked: true })]));
    await daemon.refresh();

    expect(savedIds()).toEqual(["a"]);
    expect(transfers.targets).toEqual(["a"]);

    getStatus.mockResolvedValue(status([device("a"), device("b")]));
    await daemon.refresh();
    transfers.clearDraft();
    transfers.offer(["/tmp/b.bin"]);
    expect(transfers.targets).toEqual(["a"]);
  });

  it("prunes durable storage with the picker closed", async () => {
    seed(["a", "b"]);
    getStatus.mockResolvedValue(status([device("a")]));

    await daemon.refresh();

    expect(savedIds()).toEqual(["a"]);
    expect(transfers.picked).toEqual([]);
  });

  it("keeps a saved empty set when the last recipient is pruned", async () => {
    seed(["b"]);
    getStatus.mockResolvedValue(status([device("a")]));

    await daemon.refresh();

    expect(stored()).toBe("[]");
    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual([]);
  });

  it("clears every saved recipient for a running status with no paired devices", async () => {
    seed(["a", "b"]);
    getStatus.mockResolvedValue(status([]));

    await daemon.refresh();

    expect(stored()).toBe("[]");
  });

  it("preserves saved and pending draft edits through failures and disconnects", async () => {
    seed(["a", "b"]);
    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/a.bin"]);
    transfers.toggleTarget("a");
    expect(transfers.targets).toEqual(["b"]);

    getStatus.mockRejectedValue(new Error("connection refused"));
    await daemon.refresh();
    expect(daemon.status).toBeNull();
    expect(savedIds()).toEqual(["a", "b"]);
    expect(transfers.targets).toEqual(["b"]);

    getStatus.mockResolvedValue(
      status([device("a", { online: false }), device("b", { online: false })]),
    );
    await daemon.refresh();
    expect(savedIds()).toEqual(["a", "b"]);
    expect(transfers.targets).toEqual(["b"]);

    getStatus.mockResolvedValue(status([], { running: false }));
    await daemon.refresh();
    expect(savedIds()).toEqual(["a", "b"]);
    expect(transfers.targets).toEqual(["b"]);

    getStatus.mockResolvedValue(status([device("a"), device("b")]));
    await daemon.refresh();
    expect(savedIds()).toEqual(["a", "b"]);
    expect(transfers.targets).toEqual(["b"]);
  });

  it("prunes saved and draft recipients after a local revoke", () => {
    seed(["a", "b"]);
    daemon.status = status([device("a"), device("b")]);
    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["a", "b"]);

    forgetShareRecipient("self", "b");

    expect(savedIds()).toEqual(["a"]);
    expect(transfers.targets).toEqual(["a"]);

    seed(["b"]);
    forgetShareRecipient("self", "b");
    expect(stored()).toBe("[]");
  });

  it("ignores a stale status response after a newer one", async () => {
    seed(["b"]);
    const older = deferred<GetStatusResponse>();
    const newer = deferred<GetStatusResponse>();
    getStatus.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise);

    const first = daemon.refresh();
    const second = daemon.refresh();

    newer.resolve(status([device("a")]));
    await second;
    expect(daemon.devices.map((item) => item.deviceId)).toEqual(["a"]);
    expect(stored()).toBe("[]");

    older.resolve(status([device("a"), device("b")]));
    await first;

    expect(daemon.devices.map((item) => item.deviceId)).toEqual(["a"]);
    expect(stored()).toBe("[]");
  });

  it("ignores a stale failure after a newer successful status", async () => {
    const older = deferred<GetStatusResponse>();
    const newer = deferred<GetStatusResponse>();
    getStatus.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise);

    const first = daemon.refresh();
    const second = daemon.refresh();

    newer.resolve(status([device("a")]));
    await second;
    older.reject(new Error("connection refused"));
    await first;

    expect(daemon.connected).toBe(true);
    expect(daemon.error).toBeNull();
    expect(daemon.devices.map((item) => item.deviceId)).toEqual(["a"]);
  });
});
