import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { tick } from "svelte";
import {
  CancelMediatedPairResponseSchema,
  ConfirmationScope,
  ConfirmationSide,
  DeviceSchema,
  GetStatusResponseSchema,
  MediatedDeviceSchema,
  MediatedPairDirection,
  MediatedPairSchema,
  MediatedPairState,
  Path,
  Platform,
  RestoreDeviceResponseSchema,
  RetryDeviceResponseSchema,
  RevokeDeviceResponseSchema,
  Role,
  SasSchema,
  SetDeviceAutomaticClipboardUpdateResponseSchema,
  SetDeviceConfirmationResponseSchema,
  SetDeviceRemoteSettingsResponseSchema,
  StartMediatedPairResponseSchema,
} from "../api/gen/unison/local/v1/local_pb";
import { client } from "../api/client";
import { daemon } from "../daemon.svelte";
import { shareRecipientsKey } from "../fileShareRecipients";
import { mediated } from "../mediated.svelte";
import { transfers } from "../transfers.svelte";
import Devices from "./Devices.svelte";

vi.mock("../api/client", () => ({
  client: {
    getStatus: vi.fn(),
    retryDevice: vi.fn(),
    restoreDevice: vi.fn(),
    setDeviceAutomaticClipboardUpdate: vi.fn(),
    setDeviceConfirmation: vi.fn(),
    setDeviceRemoteSettings: vi.fn(),
    revokeDevice: vi.fn(),
    startMediatedPair: vi.fn(),
    cancelMediatedPair: vi.fn(),
  },
}));

const getStatus = vi.mocked(client.getStatus);
const setDeviceAutomaticClipboardUpdate = vi.mocked(client.setDeviceAutomaticClipboardUpdate);
const setDeviceConfirmation = vi.mocked(client.setDeviceConfirmation);
const setDeviceRemoteSettings = vi.mocked(client.setDeviceRemoteSettings);
const revokeDevice = vi.mocked(client.revokeDevice);
const retryDevice = vi.mocked(client.retryDevice);
const restoreDevice = vi.mocked(client.restoreDevice);
const startMediatedPair = vi.mocked(client.startMediatedPair);
const cancelMediatedPair = vi.mocked(client.cancelMediatedPair);

const MAC_UA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML)";
const WINDOWS_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36";
const originalUserAgent = navigator.userAgent;

/** setUserAgent makes the platform helpers read the given user agent. */
function setUserAgent(userAgent: string): void {
  Object.defineProperty(navigator, "userAgent", { value: userAgent, configurable: true });
}

afterEach(() => {
  setUserAgent(originalUserAgent);
  transfers.clearDraft();
  localStorage.clear();
});

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  transfers.clearDraft();
  mediated.pairs = [];
  mediated.notice = null;
  mediated.answering = [];
  getStatus.mockResolvedValue(
    create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1"), friends("device-2")],
    }),
  );
  setDeviceAutomaticClipboardUpdate.mockResolvedValue(
    create(SetDeviceAutomaticClipboardUpdateResponseSchema, {}),
  );
  setDeviceConfirmation.mockResolvedValue(create(SetDeviceConfirmationResponseSchema, {}));
  setDeviceRemoteSettings.mockResolvedValue(create(SetDeviceRemoteSettingsResponseSchema, {}));
  revokeDevice.mockResolvedValue(create(RevokeDeviceResponseSchema, {}));
  retryDevice.mockResolvedValue(create(RetryDeviceResponseSchema, {}));
  restoreDevice.mockResolvedValue(
    create(RestoreDeviceResponseSchema, { device: personal("device-1") }),
  );
  startMediatedPair.mockResolvedValue(create(StartMediatedPairResponseSchema, {}));
  cancelMediatedPair.mockResolvedValue(create(CancelMediatedPairResponseSchema, {}));
  daemon.status = create(GetStatusResponseSchema, {
    running: true,
    deviceId: "self",
    deviceName: "This Mac",
    devices: [personal("device-1"), friends("device-2")],
  });
  daemon.error = null;
});

describe("devices screen", () => {
  it("offers the four confirmation flags and the remote permission to Personal devices only", () => {
    render(Devices);

    expect(screen.getAllByRole("checkbox")).toHaveLength(6);
    const automatic = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Automatically update clipboard on this device",
    });
    expect(automatic.checked).toBe(true);
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "This device accepts the clipboard of MacBook without asking",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "This device accepts files from MacBook without asking",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "MacBook accepts the clipboard of this device without asking",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "MacBook accepts files from this device without asking",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "Allow MacBook to change these settings",
      }),
    ).toBeTruthy();
  });

  it("names this device after the platform", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "Studio",
      devices: [personal("device-1")],
    });
    setUserAgent(WINDOWS_UA);

    render(Devices);

    expect(screen.getByText("This PC")).toBeTruthy();
    expect(screen.queryByText("This Mac")).toBeNull();
  });

  it("keeps the Mac name on macOS", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "Studio",
      devices: [personal("device-1")],
    });
    setUserAgent(MAC_UA);

    render(Devices);

    expect(screen.getByText("This Mac")).toBeTruthy();
  });

  it("names this device in the confirmation lines", () => {
    render(Devices);

    expect(screen.getByText("On this device, from MacBook")).toBeTruthy();
    expect(screen.getByText("On MacBook, from this device")).toBeTruthy();
  });

  it("labels a device that is connected over Bluetooth", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { path: Path.BLUETOOTH })],
    });

    render(Devices);

    expect(screen.getAllByText("Bluetooth").length).toBeGreaterThan(0);
    expect(screen.getByText("Connection")).toBeTruthy();
    expect(screen.getByText(/Bluetooth carries clipboard text only/)).toBeTruthy();
  });

  it("turns off the files permission of this device", async () => {
    render(Devices);
    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "This device accepts files from MacBook without asking",
    });

    await fireEvent.click(toggle);

    expect(setDeviceConfirmation).toHaveBeenCalledWith({
      deviceId: "device-1",
      require: true,
      scope: ConfirmationScope.FILES,
      side: ConfirmationSide.LOCAL,
    });
  });

  it("asks the paired device to change its clipboard flag", async () => {
    render(Devices);

    await fireEvent.click(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "MacBook accepts the clipboard of this device without asking",
      }),
    );

    expect(setDeviceConfirmation).toHaveBeenCalledWith({
      deviceId: "device-1",
      require: true,
      scope: ConfirmationScope.CLIPBOARD,
      side: ConfirmationSide.PEER,
    });
  });

  it("reports a device that cannot be reached", async () => {
    setDeviceConfirmation.mockRejectedValue(new ConnectError("peer offline", Code.Unavailable));

    render(Devices);
    await fireEvent.click(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "MacBook accepts files from this device without asking",
      }),
    );

    expect(await screen.findByText(/The device is offline/)).toBeTruthy();
  });

  it("warns about a device that speaks a newer protocol", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { protocolNewer: true })],
    });

    render(Devices);

    expect(screen.getByText("MacBook speaks a newer protocol than this app.")).toBeTruthy();
    expect(screen.getByText("Update Unison on this device to connect to it.")).toBeTruthy();
  });

  it("warns about a device that speaks an older protocol", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { protocolOlder: true })],
    });

    render(Devices);

    expect(screen.getByText("MacBook speaks an older protocol than this app.")).toBeTruthy();
    expect(screen.getByText("Update Unison on that device to connect to it.")).toBeTruthy();
  });

  it("shows the flags the device reported", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { peerRequireFileConfirmation: true })],
    });

    render(Devices);

    const files = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "MacBook accepts files from this device without asking",
    });
    const clipboard = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "MacBook accepts the clipboard of this device without asking",
    });
    expect(files.checked).toBe(false);
    expect(clipboard.checked).toBe(true);
  });

  it("keeps the flags of an offline device read only", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { online: false })],
    });

    render(Devices);

    const peer = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "MacBook accepts files from this device without asking",
    });
    const local = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "This device accepts files from MacBook without asking",
    });
    expect(peer.disabled).toBe(true);
    expect(local.disabled).toBe(false);
  });

  it("shows the remote permission the device reported", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { allowRemoteSettings: false })],
    });

    render(Devices);

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Allow MacBook to change these settings",
    });
    expect(toggle.checked).toBe(false);
  });

  it("lets the device change these settings", async () => {
    render(Devices);
    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Allow MacBook to change these settings",
    });
    expect(toggle.checked).toBe(true);

    await fireEvent.click(toggle);

    expect(setDeviceRemoteSettings).toHaveBeenCalledWith({ deviceId: "device-1", allow: false });
  });

  it("turns the remote permission back on", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { allowRemoteSettings: false })],
    });

    render(Devices);

    await fireEvent.click(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "Allow MacBook to change these settings",
      }),
    );

    expect(setDeviceRemoteSettings).toHaveBeenCalledWith({ deviceId: "device-1", allow: true });
  });

  it("keeps the remote permission of an offline device available", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { online: false })],
    });

    render(Devices);

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Allow MacBook to change these settings",
    });
    expect(toggle.disabled).toBe(false);
  });

  it("shows the automatic clipboard update value of the device", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { automaticClipboardUpdateEnabled: false })],
    });

    render(Devices);

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Automatically update clipboard on this device",
    });
    expect(toggle.checked).toBe(false);
  });

  it("turns off automatic clipboard updates for an offline Personal device", async () => {
    const status = (enabled: boolean) =>
      create(GetStatusResponseSchema, {
        running: true,
        deviceId: "self",
        deviceName: "This Mac",
        devices: [
          personal("device-1", {
            online: false,
            automaticClipboardUpdateEnabled: enabled,
          }),
        ],
      });
    daemon.status = status(true);
    getStatus.mockResolvedValue(status(false));

    render(Devices);
    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Automatically update clipboard on this device",
    });
    expect(toggle.checked).toBe(true);
    expect(toggle.disabled).toBe(false);

    await fireEvent.click(toggle);

    expect(setDeviceAutomaticClipboardUpdate).toHaveBeenCalledWith({
      deviceId: "device-1",
      enabled: false,
    });
    expect(getStatus).toHaveBeenCalled();
    await waitFor(() => expect(toggle.checked).toBe(false));
  });

  it("restores the automatic clipboard update value when the change fails and clears the notice on retry", async () => {
    const status = (enabled: boolean) =>
      create(GetStatusResponseSchema, {
        running: true,
        deviceId: "self",
        deviceName: "This Mac",
        devices: [
          personal("device-1", { online: false, automaticClipboardUpdateEnabled: enabled }),
        ],
      });
    daemon.status = status(true);
    getStatus.mockResolvedValue(status(false));
    setDeviceAutomaticClipboardUpdate.mockRejectedValueOnce(new Error("permission denied"));

    render(Devices);
    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Automatically update clipboard on this device",
    });

    await fireEvent.click(toggle);

    expect(await screen.findByText("permission denied")).toBeTruthy();
    await waitFor(() => expect(toggle.checked).toBe(true));
    expect(toggle.disabled).toBe(false);

    await fireEvent.click(toggle);

    expect(setDeviceAutomaticClipboardUpdate).toHaveBeenLastCalledWith({
      deviceId: "device-1",
      enabled: false,
    });
    await waitFor(() => expect(toggle.checked).toBe(false));
    expect(screen.queryByText("permission denied")).toBeNull();
  });

  it("keeps the automatic clipboard update switch off Friends devices", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [friends("device-2")],
    });

    render(Devices);

    expect(
      screen.queryByRole("checkbox", { name: "Automatically update clipboard on this device" }),
    ).toBeNull();
  });

  it("shows a restricted Personal device and offers to restore trust", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { restricted: true })],
    });

    render(Devices);

    expect(screen.getByText("Restricted")).toBeTruthy();
    expect(screen.getByText("Automatic exchange is restricted")).toBeTruthy();
    expect(
      screen.getByText(/Automatic clipboard, history and file exchange with MacBook is paused/),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Restore trust" })).toBeTruthy();
  });

  it("does not offer to restore trust for an unrestricted device", () => {
    render(Devices);

    expect(screen.queryByText("Restricted")).toBeNull();
    expect(screen.queryByRole("button", { name: "Restore trust" })).toBeNull();
  });

  it("keeps a device restricted until the restore succeeds", async () => {
    const status = (restricted: boolean) =>
      create(GetStatusResponseSchema, {
        running: true,
        deviceId: "self",
        deviceName: "This Mac",
        devices: [personal("device-1", { restricted })],
      });
    daemon.status = status(true);
    getStatus.mockResolvedValue(status(false));
    let finish!: (response: Awaited<ReturnType<typeof restoreDevice>>) => void;
    restoreDevice.mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Restore trust" }));

    expect(restoreDevice).toHaveBeenCalledWith({ deviceId: "device-1" });
    expect(screen.getByText("Restricted")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Restore trust" }).hasAttribute("disabled")).toBe(
      true,
    );
    expect(getStatus).not.toHaveBeenCalled();

    finish(create(RestoreDeviceResponseSchema, { device: personal("device-1") }));

    await waitFor(() => expect(screen.queryByText("Restricted")).toBeNull());
    expect(getStatus).toHaveBeenCalled();
    expect(await screen.findByText(/Trust is restored for MacBook/)).toBeTruthy();
  });

  it("keeps a device restricted and reports the failure when restoring fails", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { restricted: true })],
    });
    restoreDevice.mockRejectedValue(new Error("permission denied"));

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Restore trust" }));

    expect(await screen.findByText("permission denied")).toBeTruthy();
    expect(screen.getByText("Restricted")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Restore trust" })).toBeTruthy();
    expect(getStatus).not.toHaveBeenCalled();
  });

  it("follows restriction changes of the device status", async () => {
    const status = (restricted: boolean) =>
      create(GetStatusResponseSchema, {
        running: true,
        deviceId: "self",
        deviceName: "This Mac",
        devices: [personal("device-1", { restricted })],
      });
    daemon.status = status(false);
    render(Devices);
    expect(screen.queryByText("Restricted")).toBeNull();

    daemon.status = status(true);
    await tick();
    expect(screen.getByText("Restricted")).toBeTruthy();

    daemon.status = status(false);
    await tick();
    expect(screen.queryByText("Restricted")).toBeNull();
  });

  it("retries a device that is offline", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { online: false })],
    });

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Reconnect" }));

    expect(retryDevice).toHaveBeenCalledWith({ deviceId: "device-1" });
    expect(await screen.findByText(/Trying to reach MacBook/)).toBeTruthy();
  });

  it("revokes a device only after a confirmation", async () => {
    render(Devices);

    await fireEvent.click(screen.getAllByRole("button", { name: "Revoke" })[0]);
    expect(screen.getByText(/stops\s+trusting it/)).toBeTruthy();
    await fireEvent.click(screen.getByRole("button", { name: "Revoke device" }));

    expect(revokeDevice).toHaveBeenCalledWith({ deviceId: "device-1" });
    expect(getStatus).toHaveBeenCalled();
  });

  it("keeps the device when the confirmation is canceled", async () => {
    render(Devices);

    await fireEvent.click(screen.getAllByRole("button", { name: "Revoke" })[0]);
    await fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(revokeDevice).not.toHaveBeenCalled();
  });

  it("removes a revoked device from saved file share recipients with the picker closed", async () => {
    const key = shareRecipientsKey("self");
    localStorage.setItem(key, JSON.stringify(["device-1", "device-2"]));
    getStatus.mockResolvedValue(
      create(GetStatusResponseSchema, {
        running: true,
        deviceId: "self",
        deviceName: "This Mac",
        devices: [friends("device-2")],
      }),
    );
    render(Devices);

    await fireEvent.click(screen.getAllByRole("button", { name: "Revoke" })[0]);
    await fireEvent.click(screen.getByRole("button", { name: "Revoke device" }));

    await waitFor(() => expect(localStorage.getItem(key)).toBe(JSON.stringify(["device-2"])));
  });

  it("drops a revoked device from an open share draft", async () => {
    const key = shareRecipientsKey("self");
    localStorage.setItem(key, JSON.stringify(["device-1", "device-2"]));
    transfers.offer(["/tmp/a.bin"]);
    expect(transfers.targets).toEqual(["device-1", "device-2"]);
    getStatus.mockResolvedValue(
      create(GetStatusResponseSchema, {
        running: true,
        deviceId: "self",
        deviceName: "This Mac",
        devices: [friends("device-2")],
      }),
    );
    render(Devices);

    await fireEvent.click(screen.getAllByRole("button", { name: "Revoke" })[0]);
    await fireEvent.click(screen.getByRole("button", { name: "Revoke device" }));

    await waitFor(() => expect(localStorage.getItem(key)).toBe(JSON.stringify(["device-2"])));
    expect(transfers.targets).toEqual(["device-2"]);
  });

  it("keeps the saved file share recipients when revoking fails", async () => {
    const key = shareRecipientsKey("self");
    localStorage.setItem(key, JSON.stringify(["device-1", "device-2"]));
    revokeDevice.mockRejectedValue(new Error("connection lost"));
    render(Devices);

    await fireEvent.click(screen.getAllByRole("button", { name: "Revoke" })[0]);
    await fireEvent.click(screen.getByRole("button", { name: "Revoke device" }));

    expect(await screen.findByText("connection lost")).toBeTruthy();
    expect(localStorage.getItem(key)).toBe(JSON.stringify(["device-1", "device-2"]));
  });

  it("keeps the name typed while the status refreshes", async () => {
    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Rename" }));
    const input = screen.getByLabelText<HTMLInputElement>("New device name");
    await fireEvent.input(input, { target: { value: "Office MacBook" } });

    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1"), friends("device-2")],
    });
    await tick();

    expect(input.value).toBe("Office MacBook");
  });

  it("keeps the name typed through a lost connection", async () => {
    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Rename" }));
    await fireEvent.input(screen.getByLabelText<HTMLInputElement>("New device name"), {
      target: { value: "Office MacBook" },
    });

    daemon.status = null;
    await tick();
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1"), friends("device-2")],
    });
    await tick();

    expect(screen.getByLabelText<HTMLInputElement>("New device name").value).toBe("Office MacBook");
  });
});

describe("introduction of two devices", () => {
  it("offers the action when two online devices support it", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [
        personal("device-1", { supportsMediatedPair: true }),
        personal("device-2", { supportsMediatedPair: true }),
      ],
    });

    render(Devices);

    expect(screen.getByRole("button", { name: "Introduce to another device..." })).toBeTruthy();
  });

  it("keeps the action away when the second device cannot take part", () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [personal("device-1", { supportsMediatedPair: true }), personal("device-2")],
    });

    render(Devices);

    expect(screen.queryByRole("button", { name: "Introduce to another device..." })).toBeNull();
  });

  it("locks the role to Friends when one device is a Friends device", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [
        personal("device-1", { supportsMediatedPair: true }),
        friends("device-2", { online: true, supportsMediatedPair: true }),
      ],
    });

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Introduce to another device..." }));

    const personalRole = screen.getByRole<HTMLInputElement>("radio", { name: "Personal" });
    const friendsRole = screen.getByRole<HTMLInputElement>("radio", { name: "Friends" });
    expect(personalRole.disabled).toBe(true);
    expect(friendsRole.checked).toBe(true);
    expect(screen.getByText(/Friends only, because Phone is a Friends device/)).toBeTruthy();

    await fireEvent.click(screen.getByRole("button", { name: "Introduce" }));
    expect(startMediatedPair).toHaveBeenCalledWith({
      peerA: "device-1",
      peerB: "device-2",
      role: Role.FRIENDS,
    });
  });

  it("introduces the chosen device and shows the code of the exchange", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [
        personal("device-1", { supportsMediatedPair: true }),
        personal("device-2", { name: "Studio", supportsMediatedPair: true }),
      ],
    });
    startMediatedPair.mockResolvedValue(
      create(StartMediatedPairResponseSchema, { pair: exchange() }),
    );

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Introduce to another device..." }));
    await fireEvent.click(screen.getByRole("button", { name: "Introduce" }));

    expect(startMediatedPair).toHaveBeenCalledWith({
      peerA: "device-1",
      peerB: "device-2",
      role: Role.PERSONAL,
    });
    expect(await screen.findByText("Waiting for both devices to confirm.")).toBeTruthy();
    expect(screen.getByText("123 456")).toBeTruthy();
  });

  it("introduces the device picked in the dialog", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [
        personal("device-1", { supportsMediatedPair: true }),
        personal("device-2", { name: "Studio", supportsMediatedPair: true }),
        personal("device-3", { name: "Office", supportsMediatedPair: true }),
      ],
    });

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Introduce to another device..." }));
    await fireEvent.change(screen.getByLabelText("Second device"), {
      target: { value: "device-3" },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Introduce" }));

    expect(startMediatedPair).toHaveBeenCalledWith({
      peerA: "device-1",
      peerB: "device-3",
      role: Role.PERSONAL,
    });
  });

  it("cancels a running exchange", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [
        personal("device-1", { supportsMediatedPair: true }),
        personal("device-2", { name: "Studio", supportsMediatedPair: true }),
      ],
    });
    startMediatedPair.mockResolvedValue(
      create(StartMediatedPairResponseSchema, { pair: exchange() }),
    );

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Introduce to another device..." }));
    await fireEvent.click(screen.getByRole("button", { name: "Introduce" }));
    await fireEvent.click(await screen.findByRole("button", { name: "Cancel the introduction" }));

    expect(cancelMediatedPair).toHaveBeenCalledWith({ sessionId: "s1" });
    expect(await screen.findByText("The introduction is canceled.")).toBeTruthy();
  });

  it("shows an exchange the daemon still holds", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [
        personal("device-1", { supportsMediatedPair: true }),
        personal("device-2", { name: "Studio", supportsMediatedPair: true }),
      ],
    });
    mediated.pairs = [exchange()];

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Introduce to another device..." }));

    expect(screen.queryByLabelText("Second device")).toBeNull();
    expect(screen.getByText("Waiting for both devices to confirm.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Cancel the introduction" })).toBeTruthy();
  });

  it("renders a verification code with repeated emoji", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      devices: [
        personal("device-1", { supportsMediatedPair: true }),
        personal("device-2", { name: "Studio", supportsMediatedPair: true }),
      ],
    });
    const repeated = exchange();
    repeated.sas = create(SasSchema, { digits: "654321", emoji: ["🐶", "🐶", "🐱", "🐶"] });
    mediated.pairs = [repeated];

    render(Devices);
    await fireEvent.click(screen.getByRole("button", { name: "Introduce to another device..." }));

    expect(screen.getByText("654 321")).toBeTruthy();
    expect(screen.getAllByText("🐶")).toHaveLength(3);
  });
});

/** exchange builds a running introduction of the two devices. */
function exchange() {
  return create(MediatedPairSchema, {
    sessionId: "s1",
    direction: MediatedPairDirection.MEDIATOR,
    state: MediatedPairState.WAITING,
    role: Role.PERSONAL,
    peerA: create(MediatedDeviceSchema, {
      deviceId: "device-1",
      name: "MacBook",
      platform: Platform.MACOS,
    }),
    peerB: create(MediatedDeviceSchema, {
      deviceId: "device-2",
      name: "Studio",
      platform: Platform.WINDOWS,
    }),
    sas: create(SasSchema, { digits: "123456", emoji: ["🔒", "🚀", "🌍", "🎁"] }),
  });
}

function personal(
  id: string,
  fields: {
    name?: string;
    peerRequireConfirmation?: boolean;
    peerRequireFileConfirmation?: boolean;
    allowRemoteSettings?: boolean;
    automaticClipboardUpdateEnabled?: boolean;
    online?: boolean;
    path?: Path;
    protocolNewer?: boolean;
    protocolOlder?: boolean;
    supportsMediatedPair?: boolean;
    restricted?: boolean;
  } = {},
) {
  return create(DeviceSchema, {
    deviceId: id,
    name: "MacBook",
    role: Role.PERSONAL,
    platform: Platform.MACOS,
    online: true,
    // The daemon allows the change of these settings until the user denies it.
    allowRemoteSettings: true,
    automaticClipboardUpdateEnabled: true,
    ...fields,
  });
}

function friends(id: string, fields: { online?: boolean; supportsMediatedPair?: boolean } = {}) {
  return create(DeviceSchema, {
    deviceId: id,
    name: "Phone",
    role: Role.FRIENDS,
    platform: Platform.ANDROID,
    ...fields,
  });
}
