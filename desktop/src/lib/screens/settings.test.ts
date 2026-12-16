import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { tick } from "svelte";
import {
  BluetoothAdapter,
  BluetoothPermission,
  BluetoothStateSchema,
  DeviceSchema,
  EventKind,
  EventSchema,
  FriendsDiscoverySchema,
  GetRelayResponseSchema,
  ExportSettingsResponseSchema,
  GetSettingsResponseSchema,
  GetStatusResponseSchema,
  ImportSettingsResponseSchema,
  PolicyAction,
  PolicyCellSchema,
  PolicyRowSchema,
  RelaySchema,
  RenameDeviceResponseSchema,
  SetFriendsDiscoveryResponseSchema,
  SettingsSchema,
  UpdateSettingsResponseSchema,
  type BluetoothState,
  type Event as DaemonEvent,
  type Settings as SettingsMessage,
} from "../api/gen/unison/local/v1/local_pb";
import { client } from "../api/client";
import { daemon } from "../daemon.svelte";
import { dashboard, DEFAULT_DASHBOARD_LIMIT } from "../dashboard.svelte";
import { pickFolder } from "../files";
import { checkNow, getUpdaterState, onUpdaterState, setConfig } from "../updater";
import { updater } from "../updater.svelte";
import type { UpdaterSnapshot } from "../updater";
import { relayDraft } from "../relayDraft.svelte";
import { setSentryEnabled } from "../sentry";
import {
  pickSettingsSource,
  pickSettingsTarget,
  readSettingsFile,
  writeSettingsFile,
} from "../settingsFileIO";
import Settings from "./Settings.svelte";

vi.mock("../files", () => ({
  pickFiles: vi.fn(),
  pickFolder: vi.fn(),
}));

vi.mock("../sentry", () => ({
  setSentryEnabled: vi.fn(),
}));

vi.mock("../login", () => ({
  loginItemStatus: vi.fn().mockResolvedValue({ status: "enabled" }),
  setLoginItem: vi.fn((enabled: boolean) =>
    Promise.resolve({ status: enabled ? "enabled" : "not_registered" }),
  ),
}));

vi.mock("../settingsFileIO", () => ({
  pickSettingsSource: vi.fn(),
  pickSettingsTarget: vi.fn(),
  readSettingsFile: vi.fn(),
  writeSettingsFile: vi.fn(),
}));

vi.mock("../updater", () => ({
  getUpdaterState: vi.fn(),
  onUpdaterState: vi.fn().mockResolvedValue(() => {}),
  setConfig: vi.fn(),
  checkNow: vi.fn(),
  dismissUpdate: vi.fn(),
  installUpdate: vi.fn(),
  cancelUpdate: vi.fn(),
}));

vi.mock("../journalIO", () => ({
  copyText: vi.fn(),
  journalEnabled: vi.fn().mockResolvedValue(false),
  readAllLines: vi.fn().mockResolvedValue([]),
  readLines: vi.fn().mockResolvedValue([]),
  recordFailure: vi.fn(),
  saveLog: vi.fn(),
  shareLog: vi.fn(),
  shellInfo: vi.fn().mockResolvedValue({ appVersion: "0.1.0", os: "macOS 14.5" }),
  writeLog: vi.fn(),
}));

const pickFolderMock = vi.mocked(pickFolder);
const setSentryEnabledMock = vi.mocked(setSentryEnabled);
const pickSettingsTargetMock = vi.mocked(pickSettingsTarget);
const pickSettingsSourceMock = vi.mocked(pickSettingsSource);
const readSettingsFileMock = vi.mocked(readSettingsFile);
const writeSettingsFileMock = vi.mocked(writeSettingsFile);

vi.mock("../api/client", () => ({
  client: {
    getStatus: vi.fn(),
    getSettings: vi.fn(),
    updateSettings: vi.fn(),
    renameDevice: vi.fn(),
    setFriendsDiscovery: vi.fn(),
    getRelay: vi.fn(),
    setRelay: vi.fn(),
    relayOff: vi.fn(),
    exportSettings: vi.fn(),
    importSettings: vi.fn(),
  },
}));

const getUpdaterStateMock = vi.mocked(getUpdaterState);
const onUpdaterStateMock = vi.mocked(onUpdaterState);
const setConfigMock = vi.mocked(setConfig);
const checkNowMock = vi.mocked(checkNow);
const getStatus = vi.mocked(client.getStatus);
const getSettings = vi.mocked(client.getSettings);
const updateSettings = vi.mocked(client.updateSettings);
const renameDevice = vi.mocked(client.renameDevice);
const setFriendsDiscovery = vi.mocked(client.setFriendsDiscovery);
const getRelay = vi.mocked(client.getRelay);
const exportSettings = vi.mocked(client.exportSettings);
const importSettings = vi.mocked(client.importSettings);

const MAC_UA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML)";
const WINDOWS_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36";
const LINUX_UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36";
const originalUserAgent = navigator.userAgent;

/** setUserAgent makes the platform helpers read the given user agent. */
function setUserAgent(userAgent: string): void {
  Object.defineProperty(navigator, "userAgent", { value: userAgent, configurable: true });
}

afterEach(() => {
  setUserAgent(originalUserAgent);
});

const megabyte = 1n << 20n;

/** Settings with the default policy table. */
function settings(): SettingsMessage {
  const cell = (action: PolicyAction, megabytes: number) =>
    create(PolicyCellSchema, { action, maxSizeBytes: BigInt(megabytes) * megabyte });
  const row = (text: PolicyAction, image: PolicyAction, files: PolicyAction, relay: boolean) =>
    create(PolicyRowSchema, {
      text: cell(text, 10),
      image: cell(image, 10),
      files: cell(files, 10),
      relay,
    });
  return create(SettingsSchema, {
    deviceName: "This Mac",
    unmetered: row(PolicyAction.AUTO, PolicyAction.AUTO, PolicyAction.METADATA, true),
    metered: row(PolicyAction.AUTO, PolicyAction.AUTO, PolicyAction.METADATA, true),
    roaming: row(PolicyAction.AUTO, PolicyAction.METADATA, PolicyAction.METADATA, false),
    dataSaver: row(PolicyAction.AUTO, PolicyAction.METADATA, PolicyAction.METADATA, false),
    relayMaxSizeBytes: megabyte,
    historyTtlTextSeconds: 86400n,
    historyTtlImageSeconds: 7n * 86400n,
    historyTtlFilesSeconds: 7n * 86400n,
    downloadsDir: "/Users/me/Downloads/Unison",
    sentryEnabled: false,
    stripTracking: true,
    allowRemoteSettings: true,
    bluetoothEnabled: false,
    bluetoothPreferText: true,
    inactivityThresholdDays: 7n,
  });
}

/** bluetoothState is the Bluetooth state of a running daemon. */
function bluetoothState(fields: Partial<Omit<BluetoothState, "$typeName">> = {}): BluetoothState {
  return create(BluetoothStateSchema, {
    supported: true,
    permission: BluetoothPermission.UNSPECIFIED,
    adapter: BluetoothAdapter.UNSPECIFIED,
    ...fields,
  });
}

/** statusOf builds the status of a running daemon. */
function statusOf(bluetooth: BluetoothState = bluetoothState()) {
  return create(GetStatusResponseSchema, {
    running: true,
    deviceId: "self",
    deviceName: "This Mac",
    friendsDiscovery: create(FriendsDiscoverySchema, {}),
    bluetooth,
  });
}

/** updaterSnapshot returns the state of the updater of a test. */ function updaterSnapshot(
  overrides: Partial<UpdaterSnapshot> = {},
): UpdaterSnapshot {
  return {
    currentVersion: "0.2.5",
    supported: true,
    unsupportedReason: null,
    config: {
      enabled: false,
      betaChannel: false,
      interval: "daily",
      lastCheckedUnixMs: null,
      dismissedVersion: null,
      lastEtag: null,
    },
    status: { kind: "idle" },
    available: null,
    dismissed: false,
    ...overrides,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  updater.snapshot = null;
  updater.dialogOpen = false;
  updater.failure = null;
  onUpdaterStateMock.mockResolvedValue(() => {});
  getUpdaterStateMock.mockResolvedValue(updaterSnapshot());
  setConfigMock.mockImplementation((changes) =>
    Promise.resolve(
      updaterSnapshot({
        config: { ...updaterSnapshot().config, ...changes },
      }),
    ),
  );
  checkNowMock.mockResolvedValue(updaterSnapshot({ status: { kind: "up_to_date" } }));
  setSentryEnabledMock.mockResolvedValue();
  relayDraft.url = "";
  relayDraft.token = "";
  relayDraft.filesOnRequest = true;
  relayDraft.ready = false;
  getStatus.mockResolvedValue(statusOf());
  getSettings.mockResolvedValue(create(GetSettingsResponseSchema, { settings: settings() }));
  updateSettings.mockResolvedValue(create(UpdateSettingsResponseSchema, { settings: settings() }));
  renameDevice.mockResolvedValue(
    create(RenameDeviceResponseSchema, {
      device: create(DeviceSchema, { deviceId: "self", name: "This Mac" }),
    }),
  );
  getRelay.mockResolvedValue(create(GetRelayResponseSchema, { relay: create(RelaySchema, {}) }));
  setFriendsDiscovery.mockResolvedValue(
    create(SetFriendsDiscoveryResponseSchema, {
      friendsDiscovery: create(FriendsDiscoverySchema, {
        on: true,
        untilUnixMs: BigInt(Date.now() + 15 * 60_000),
      }),
    }),
  );
  daemon.status = statusOf();
  daemon.error = null;
});

/** openTab switches the settings to the named tab. */
async function openTab(name: string): Promise<void> {
  await fireEvent.click(await screen.findByRole("tab", { name }));
}

describe("settings screen", () => {
  it("opens on the General tab", async () => {
    render(Settings);

    const tab = await screen.findByRole("tab", { name: "General" });
    expect(tab.getAttribute("aria-selected")).toBe("true");
    expect(await screen.findByText("Appearance")).toBeTruthy();
    expect(screen.queryByText("Network policy")).toBeNull();
  });

  it("moves between the tabs with the keyboard", async () => {
    render(Settings);

    const general = await screen.findByRole("tab", { name: "General" });
    await fireEvent.keyDown(general, { key: "ArrowRight" });

    expect(screen.getByRole("tab", { name: "Clipboard" }).getAttribute("aria-selected")).toBe(
      "true",
    );
    expect(screen.getByText("History")).toBeTruthy();
  });

  it("shows the sections of every tab", async () => {
    render(Settings);

    await openTab("Clipboard");
    expect(await screen.findByText("History")).toBeTruthy();
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", { name: /Remove tracking parameters/ }),
    ).toBeTruthy();

    await openTab("Files");
    expect(await screen.findByText("Network policy")).toBeTruthy();
    expect(screen.getByText("Received Files")).toBeTruthy();

    await openTab("Network");
    expect(await screen.findByText("Relay")).toBeTruthy();
    expect(screen.getByRole<HTMLInputElement>("checkbox", { name: /Find friends/ })).toBeTruthy();

    await openTab("Privacy");
    expect(
      await screen.findByRole<HTMLInputElement>("checkbox", {
        name: /Send errors to the developer/,
      }),
    ).toBeTruthy();
    expect(screen.queryByText("Network policy")).toBeNull();
  });

  it("shows the folder of the received files", async () => {
    render(Settings);
    await openTab("Files");

    expect(await screen.findByText("/Users/me/Downloads/Unison")).toBeTruthy();
  });

  it("names this device after the platform", async () => {
    setUserAgent(WINDOWS_UA);

    render(Settings);

    expect(await screen.findByText("This PC")).toBeTruthy();
    expect(screen.queryByText("This Mac")).toBeNull();
  });

  it("keeps the Mac name on macOS", async () => {
    setUserAgent(MAC_UA);

    render(Settings);

    expect(await screen.findByText("This Mac")).toBeTruthy();
  });

  it("names this device on Linux", async () => {
    setUserAgent(LINUX_UA);

    render(Settings);

    expect(await screen.findByText("This computer")).toBeTruthy();
  });

  it("keeps a notice visible after switching the tab", async () => {
    updateSettings.mockRejectedValue(new Error("the daemon is busy"));
    render(Settings);
    await openTab("Files");

    await fireEvent.click(await screen.findByRole("button", { name: "Reset to defaults" }));
    expect(await screen.findByText("the daemon is busy")).toBeTruthy();

    await openTab("Network");

    expect(screen.getByText("the daemon is busy")).toBeTruthy();
  });

  it("stores the number of items of the dashboard", async () => {
    localStorage.removeItem("unison.dashboard.limit");
    dashboard.limit = DEFAULT_DASHBOARD_LIMIT;
    render(Settings);

    await fireEvent.change(await screen.findByLabelText("Items in each tab"), {
      target: { value: "24" },
    });

    expect(dashboard.limit).toBe(24);
    expect(localStorage.getItem("unison.dashboard.limit")).toBe("24");
  });

  it("saves the folder the user picked", async () => {
    pickFolderMock.mockResolvedValue("/Volumes/Data/Inbox");
    render(Settings);
    await openTab("Files");

    await fireEvent.click(await screen.findByRole("button", { name: "Choose folder" }));

    expect(updateSettings).toHaveBeenCalledWith({ downloadsDir: "/Volumes/Data/Inbox" });
  });

  it("keeps the folder when the dialog is closed", async () => {
    pickFolderMock.mockResolvedValue(null);
    render(Settings);
    await openTab("Files");

    await fireEvent.click(await screen.findByRole("button", { name: "Choose folder" }));

    expect(updateSettings).not.toHaveBeenCalled();
  });

  it("opens the application log page", async () => {
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: /Application log/ }));

    expect(await screen.findByRole("button", { name: "Back" })).toBeTruthy();
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", { name: /Record the application log/ }),
    ).toBeTruthy();

    await fireEvent.click(screen.getByRole("button", { name: "Back" }));

    expect(await screen.findByText("Appearance")).toBeTruthy();
  });

  it("goes back to the default folder", async () => {
    render(Settings);
    await openTab("Files");

    await fireEvent.click(await screen.findByRole("button", { name: "Use default folder" }));

    expect(updateSettings).toHaveBeenCalledWith({ downloadsDir: "" });
  });

  it("turns the search for friends on", async () => {
    render(Settings);
    await openTab("Network");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", { name: /Find friends/ });
    expect(toggle.checked).toBe(false);
    expect(screen.getByText(/Both devices have to turn it on/)).toBeTruthy();

    await fireEvent.click(toggle);

    expect(setFriendsDiscovery).toHaveBeenCalledWith({ on: true });
    expect(getStatus).toHaveBeenCalled();
  });

  it("shows the remaining time of a running search", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      friendsDiscovery: create(FriendsDiscoverySchema, {
        on: true,
        untilUnixMs: BigInt(Date.now() + 5 * 60_000),
      }),
    });

    render(Settings);
    await openTab("Network");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", { name: /Find friends/ });
    expect(toggle.checked).toBe(true);
    expect(screen.getByText(/Searching for \d+:\d\d/)).toBeTruthy();
    expect(screen.getByText(/Turn it on on the other device too/)).toBeTruthy();
  });

  it("turns the running search off", async () => {
    daemon.status = create(GetStatusResponseSchema, {
      running: true,
      deviceId: "self",
      deviceName: "This Mac",
      friendsDiscovery: create(FriendsDiscoverySchema, {
        on: true,
        untilUnixMs: BigInt(Date.now() + 60_000),
      }),
    });
    getRelay.mockResolvedValue(create(GetRelayResponseSchema, { relay: create(RelaySchema, {}) }));
    setFriendsDiscovery.mockResolvedValue(
      create(SetFriendsDiscoveryResponseSchema, {
        friendsDiscovery: create(FriendsDiscoverySchema, {}),
      }),
    );

    render(Settings);
    await openTab("Network");

    await fireEvent.click(screen.getByRole<HTMLInputElement>("checkbox", { name: /Find friends/ }));

    expect(setFriendsDiscovery).toHaveBeenCalledWith({ on: false });
  });

  it("keeps Bluetooth off by default and names the fallback", async () => {
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");

    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Send text over Bluetooth/,
    });
    expect(toggle.checked).toBe(false);
    expect(screen.getByText("Off - Text uses the local network or the relay.")).toBeTruthy();
    expect(screen.getByText(/Bluetooth carries clipboard text only/)).toBeTruthy();
  });

  it("turns Bluetooth on", async () => {
    updateSettings.mockResolvedValue(
      create(UpdateSettingsResponseSchema, {
        settings: { ...settings(), bluetoothEnabled: true },
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");

    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Send text over Bluetooth/,
    });
    await fireEvent.click(toggle);

    expect(updateSettings).toHaveBeenCalledWith({ bluetoothEnabled: true });
    expect(toggle.checked).toBe(true);
    expect(getStatus).toHaveBeenCalled();
  });

  it("keeps the Bluetooth switch off and reports a refused change", async () => {
    updateSettings.mockRejectedValue(new Error("the daemon is busy"));
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");

    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Send text over Bluetooth/,
    });
    await fireEvent.click(toggle);

    expect(await screen.findByText("the daemon is busy")).toBeTruthy();
    expect(toggle.checked).toBe(false);
  });

  it("turns the preference for text off", async () => {
    updateSettings.mockResolvedValue(
      create(UpdateSettingsResponseSchema, {
        settings: { ...settings(), bluetoothPreferText: false },
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");

    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Prefer Bluetooth to the relay for text/,
    });
    expect(toggle.checked).toBe(true);

    await fireEvent.click(toggle);

    expect(updateSettings).toHaveBeenCalledWith({ bluetoothPreferText: false });
    expect(toggle.checked).toBe(false);
  });

  it("disables the switches without a backend", async () => {
    daemon.status = statusOf(bluetoothState({ supported: false }));
    render(Settings);
    await openTab("Network");

    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Send text over Bluetooth/,
    });
    expect(toggle.disabled).toBe(true);
    expect(screen.getByText("Not available")).toBeTruthy();
    expect(screen.getByText(/no Bluetooth backend for this system/)).toBeTruthy();
  });

  it("allows turning off a stored Bluetooth value without a backend", async () => {
    getSettings.mockResolvedValue(
      create(GetSettingsResponseSchema, {
        settings: { ...settings(), bluetoothEnabled: true },
      }),
    );
    updateSettings.mockResolvedValue(
      create(UpdateSettingsResponseSchema, {
        settings: { ...settings(), bluetoothEnabled: false },
      }),
    );
    daemon.status = statusOf(bluetoothState({ supported: false }));
    render(Settings);
    await openTab("Network");

    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Send text over Bluetooth/,
    });
    expect(toggle.checked).toBe(true);
    expect(toggle.disabled).toBe(false);

    await fireEvent.click(toggle);

    expect(updateSettings).toHaveBeenCalledWith({ bluetoothEnabled: false });
    expect(toggle.checked).toBe(false);
  });

  it("explains a denied permission on macOS", async () => {
    setUserAgent(MAC_UA);
    daemon.status = statusOf(
      bluetoothState({ enabled: true, permission: BluetoothPermission.DENIED }),
    );
    render(Settings);
    await openTab("Network");

    expect(await screen.findByText("Permission needed")).toBeTruthy();
    expect(screen.getByText(/System Settings > Privacy & Security > Bluetooth/)).toBeTruthy();
  });

  it("asks for the adapter when Bluetooth is off", async () => {
    daemon.status = statusOf(bluetoothState({ enabled: true, adapter: BluetoothAdapter.OFF }));
    render(Settings);
    await openTab("Network");

    expect(await screen.findByText("Bluetooth is off")).toBeTruthy();
    expect(screen.getByText("Turn Bluetooth on in the settings of the computer.")).toBeTruthy();
  });

  it("shows the detail of a backend that cannot start", async () => {
    daemon.status = statusOf(
      bluetoothState({ enabled: true, detail: "the GATT server is unavailable" }),
    );
    render(Settings);
    await openTab("Network");

    expect(await screen.findByText("Not working")).toBeTruthy();
    expect(screen.getByText("the GATT server is unavailable")).toBeTruthy();
  });

  it("follows the Bluetooth state of the daemon without reloading the settings", async () => {
    const handlers: ((event: DaemonEvent) => void)[] = [];
    const subscribe = vi.spyOn(daemon, "onEvent").mockImplementation((handler) => {
      handlers.push(handler);
      return () => {};
    });
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");
    const toggle = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Send text over Bluetooth/,
    });
    const loads = getSettings.mock.calls.length;

    for (const handler of handlers) {
      handler(
        create(EventSchema, {
          kind: EventKind.BLUETOOTH,
          bluetooth: bluetoothState({ enabled: true, preferText: false }),
        }),
      );
    }
    await tick();

    expect(subscribe).toHaveBeenCalled();
    expect(toggle.checked).toBe(true);
    expect(getSettings).toHaveBeenCalledTimes(loads);
    subscribe.mockRestore();
  });

  it("shows the stored inactivity threshold", async () => {
    getSettings.mockResolvedValue(
      create(GetSettingsResponseSchema, {
        settings: { ...settings(), inactivityThresholdDays: 14n },
      }),
    );
    render(Settings);
    await openTab("Network");

    const input = await screen.findByLabelText<HTMLInputElement>("Inactivity threshold in days");
    await waitFor(() => expect(input.value).toBe("14"));
  });

  it("saves the inactivity threshold and shows the value of the response", async () => {
    updateSettings.mockResolvedValue(
      create(UpdateSettingsResponseSchema, {
        settings: { ...settings(), inactivityThresholdDays: 21n },
      }),
    );
    render(Settings);
    await openTab("Network");
    const input = await screen.findByLabelText<HTMLInputElement>("Inactivity threshold in days");

    await fireEvent.input(input, { target: { value: "14" } });
    await fireEvent.click(screen.getByRole("button", { name: "Save inactivity threshold" }));

    expect(updateSettings).toHaveBeenCalledWith({ inactivityThresholdDays: 14n });
    await waitFor(() => expect(input.value).toBe("21"));
    expect(await screen.findByText("The inactivity threshold is saved.")).toBeTruthy();
  });

  it("refuses an invalid inactivity threshold without saving", async () => {
    render(Settings);
    await openTab("Network");
    const input = await screen.findByLabelText<HTMLInputElement>("Inactivity threshold in days");
    const save = screen.getByRole("button", { name: "Save inactivity threshold" });

    for (const value of ["0", "-3", "1.5", "soon", "106752", ""]) {
      await fireEvent.input(input, { target: { value } });
      await fireEvent.click(save);

      expect(screen.getByText("Use a whole number of days from 1 to 106751.")).toBeTruthy();
      expect(updateSettings).not.toHaveBeenCalled();
      expect(input.value).toBe("7");
    }
  });

  it("restores the stored inactivity threshold when saving fails", async () => {
    updateSettings.mockRejectedValue(new Error("the daemon is busy"));
    render(Settings);
    await openTab("Network");
    const input = await screen.findByLabelText<HTMLInputElement>("Inactivity threshold in days");

    await fireEvent.input(input, { target: { value: "14" } });
    await fireEvent.click(screen.getByRole("button", { name: "Save inactivity threshold" }));

    expect(await screen.findByText("the daemon is busy")).toBeTruthy();
    expect(input.value).toBe("7");
  });

  it("shows the policy table of the daemon", async () => {
    render(Settings);
    await openTab("Files");

    expect(await screen.findByText("Network policy")).toBeTruthy();
    expect(screen.getByLabelText<HTMLSelectElement>("Metered Text action").value).toBe(
      String(PolicyAction.AUTO),
    );
    expect(screen.getByLabelText<HTMLInputElement>("Metered Text limit").value).toBe("10");
    expect(screen.getByLabelText<HTMLSelectElement>("Roaming Images action").value).toBe(
      String(PolicyAction.METADATA),
    );
    expect(screen.getByLabelText<HTMLInputElement>("Roaming relay").checked).toBe(false);
    expect(screen.getByLabelText<HTMLInputElement>("Relay limit").value).toBe("1");
  });

  it("saves a new threshold with the whole table", async () => {
    render(Settings);
    await openTab("Files");

    await fireEvent.change(await screen.findByLabelText("Metered Text limit"), {
      target: { value: "4" },
    });

    const request = updateSettings.mock.calls.at(-1)?.[0];
    expect(request?.metered?.text?.maxSizeBytes).toBe(4n * megabyte);
    expect(request?.unmetered?.text?.action).toBe(PolicyAction.AUTO);
    expect(request?.roaming?.relay).toBe(false);
    expect(request?.relayMaxSizeBytes).toBe(megabyte);
  });

  it("changes the action of a cell", async () => {
    render(Settings);
    await openTab("Files");

    await fireEvent.change(await screen.findByLabelText("Roaming Images action"), {
      target: { value: String(PolicyAction.AUTO) },
    });

    const request = updateSettings.mock.calls.at(-1)?.[0];
    expect(request?.roaming?.image?.action).toBe(PolicyAction.AUTO);
  });

  it("shows the lifetimes of the history", async () => {
    render(Settings);
    await openTab("Clipboard");

    expect((await screen.findByLabelText<HTMLInputElement>("Text lifetime")).value).toBe("1d");
    expect(screen.getByLabelText<HTMLInputElement>("Images lifetime").value).toBe("7d");
    expect(screen.getByLabelText<HTMLInputElement>("Files lifetime").value).toBe("7d");
  });

  it("saves a new lifetime", async () => {
    render(Settings);
    await openTab("Clipboard");

    await fireEvent.change(await screen.findByLabelText<HTMLInputElement>("Text lifetime"), {
      target: { value: "30d" },
    });

    expect(updateSettings).toHaveBeenLastCalledWith({ historyTtlTextSeconds: 30n * 86400n });
  });

  it("refuses an unusable lifetime", async () => {
    render(Settings);
    await openTab("Clipboard");

    await fireEvent.change(await screen.findByLabelText("Images lifetime"), {
      target: { value: "soon" },
    });

    expect(screen.getByText(/Use a lifetime like/)).toBeTruthy();
    expect(updateSettings).not.toHaveBeenCalled();
  });

  it("resets the lifetimes to the defaults", async () => {
    render(Settings);
    await openTab("Clipboard");

    await fireEvent.click(await screen.findByRole("button", { name: "Reset lifetimes" }));

    expect(updateSettings).toHaveBeenCalledWith({ resetHistoryTtl: true });
  });

  it("resets the policy to the defaults", async () => {
    render(Settings);
    await openTab("Files");

    await fireEvent.click(await screen.findByRole("button", { name: "Reset to defaults" }));

    expect(updateSettings).toHaveBeenCalledWith({ resetPolicy: true });
  });

  it("renames this device", async () => {
    render(Settings);

    await fireEvent.input(await screen.findByLabelText<HTMLInputElement>(/Device name/), {
      target: { value: "Kitchen Mac" },
    });
    await fireEvent.click(screen.getAllByRole("button", { name: "Save" })[0]);

    expect(renameDevice).toHaveBeenCalledWith({ deviceId: "self", name: "Kitchen Mac" });
    expect(await screen.findByText(/announced to the paired devices/)).toBeTruthy();
  });

  it("allows files from new devices", async () => {
    getSettings.mockResolvedValue(
      create(GetSettingsResponseSchema, {
        settings: { ...settings(), requireConfirmation: true, requireFileConfirmation: true },
      }),
    );
    updateSettings.mockResolvedValue(
      create(UpdateSettingsResponseSchema, {
        settings: { ...settings(), requireConfirmation: true, requireFileConfirmation: false },
      }),
    );
    render(Settings);
    await openTab("Clipboard");

    const clipboard = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Allow the clipboard of new devices/,
    });
    expect(clipboard.checked).toBe(false);

    await openTab("Files");
    const files = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Allow files from new devices/,
    });
    expect(files.checked).toBe(false);

    await fireEvent.click(files);

    expect(updateSettings).toHaveBeenCalledWith({ requireFileConfirmation: false });
    expect(files.checked).toBe(true);
  });

  it("allows the paired devices to change these settings by default", async () => {
    updateSettings.mockResolvedValue(
      create(UpdateSettingsResponseSchema, {
        settings: { ...settings(), allowRemoteSettings: false },
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Allow paired devices to change these settings",
    });
    expect(toggle.checked).toBe(true);

    await fireEvent.click(toggle);

    expect(updateSettings).toHaveBeenCalledWith({ allowRemoteSettings: false });
    expect(toggle.checked).toBe(false);
  });

  it("reflects a refused remote settings switch", async () => {
    getSettings.mockResolvedValue(
      create(GetSettingsResponseSchema, {
        settings: { ...settings(), allowRemoteSettings: false },
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Allow paired devices to change these settings",
    });
    expect(toggle.checked).toBe(false);

    await fireEvent.click(toggle);

    expect(updateSettings).toHaveBeenCalledWith({ allowRemoteSettings: true });
    expect(toggle.checked).toBe(true);
  });

  it("keeps error reporting off by default", async () => {
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Privacy");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Send errors to the developer/,
    });

    expect(toggle.checked).toBe(false);
    expect(setSentryEnabled).toHaveBeenCalledWith(false);
  });

  it("passes a granted error reporting to the shell", async () => {
    getSettings.mockResolvedValue(
      create(GetSettingsResponseSchema, {
        settings: { ...settings(), sentryEnabled: true },
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Privacy");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Send errors to the developer/,
    });

    expect(toggle.checked).toBe(true);
    expect(setSentryEnabled).toHaveBeenCalledWith(true);
  });

  it("turns error reporting on", async () => {
    updateSettings.mockResolvedValue(
      create(UpdateSettingsResponseSchema, {
        settings: { ...settings(), sentryEnabled: true },
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Privacy");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Send errors to the developer/,
    });
    await fireEvent.click(toggle);

    expect(updateSettings).toHaveBeenCalledWith({ sentryEnabled: true });
    expect(setSentryEnabled).toHaveBeenCalledWith(true);
    expect(toggle.checked).toBe(true);
  });

  it("reverts the error reporting when it cannot be saved", async () => {
    updateSettings.mockRejectedValue(new Error("the daemon is busy"));
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Privacy");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Send errors to the developer/,
    });
    await fireEvent.click(toggle);

    expect(await screen.findByText("the daemon is busy")).toBeTruthy();
    expect(toggle.checked).toBe(false);
    expect(setSentryEnabled).not.toHaveBeenCalledWith(true);
  });

  it("removes the tracking parameters by default", async () => {
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Clipboard");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Remove tracking parameters/,
    });

    expect(toggle.checked).toBe(true);
  });

  it("turns the removal of tracking parameters on", async () => {
    getSettings.mockResolvedValue(
      create(GetSettingsResponseSchema, {
        settings: { ...settings(), stripTracking: false },
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Clipboard");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Remove tracking parameters/,
    });
    expect(toggle.checked).toBe(false);

    await fireEvent.click(toggle);

    expect(updateSettings).toHaveBeenCalledWith({ stripTracking: true });
    expect(toggle.checked).toBe(true);
  });

  it("reverts the removal of tracking parameters when it cannot be saved", async () => {
    getSettings.mockResolvedValue(
      create(GetSettingsResponseSchema, {
        settings: { ...settings(), stripTracking: false },
      }),
    );
    updateSettings.mockRejectedValue(new Error("the daemon is busy"));
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Clipboard");

    const toggle = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Remove tracking parameters/,
    });
    await fireEvent.click(toggle);

    expect(await screen.findByText("the daemon is busy")).toBeTruthy();
    expect(toggle.checked).toBe(false);
  });

  it("refuses an empty device name", async () => {
    render(Settings);

    await fireEvent.input(await screen.findByLabelText<HTMLInputElement>(/Device name/), {
      target: { value: "  " },
    });
    await fireEvent.click(screen.getAllByRole("button", { name: "Save" })[0]);

    expect(screen.getByText(/cannot be empty/)).toBeTruthy();
    expect(renameDevice).not.toHaveBeenCalled();
  });

  it("keeps the device name typed while the status refreshes", async () => {
    render(Settings);
    const input = await screen.findByLabelText<HTMLInputElement>(/Device name/);
    await screen.findByDisplayValue("This Mac");
    await fireEvent.input(input, { target: { value: "Kitchen Mac" } });

    daemon.status = connectedStatus();
    await tick();

    expect(input.value).toBe("Kitchen Mac");
  });

  it("keeps the device name typed through a lost connection", async () => {
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await fireEvent.input(screen.getByLabelText(/Device name/), {
      target: { value: "Kitchen Mac" },
    });

    daemon.status = null;
    await tick();
    daemon.status = connectedStatus();
    await tick();

    expect(screen.getByLabelText<HTMLInputElement>(/Device name/).value).toBe("Kitchen Mac");
  });

  it("keeps the relay address typed through a lost connection", async () => {
    getRelay.mockResolvedValue(
      create(GetRelayResponseSchema, {
        relay: create(RelaySchema, { url: "relay.example.com:443", tokenSet: true }),
      }),
    );
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Network");
    await fireEvent.input(await screen.findByLabelText(/Relay address/), {
      target: { value: "relay.mine.example:443" },
    });

    daemon.status = null;
    await tick();
    daemon.status = connectedStatus();
    await tick();

    expect(await screen.findByDisplayValue("relay.mine.example:443")).toBeTruthy();
  });

  it("keeps the lifetime typed while the status refreshes", async () => {
    render(Settings);
    await screen.findByDisplayValue("This Mac");
    await openTab("Clipboard");
    const input = await screen.findByLabelText<HTMLInputElement>("Text lifetime");
    await fireEvent.input(input, { target: { value: "30d" } });

    daemon.status = connectedStatus();
    await tick();

    expect(input.value).toBe("30d");
  });
});

describe("settings file", () => {
  it("saves the settings in the file the user picked", async () => {
    exportSettings.mockResolvedValue(
      create(ExportSettingsResponseSchema, {
        document: new TextEncoder().encode('{"schema":"unison-settings"}'),
        fileName: "unison-macos-20261124-102030.json",
      }),
    );
    pickSettingsTargetMock.mockResolvedValue("/tmp/unison-settings.json");
    writeSettingsFileMock.mockResolvedValue();
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: "Export" }));

    const request = exportSettings.mock.calls[0]?.[0];
    expect(request?.appSettings).toContain('"desktop"');
    expect(pickSettingsTargetMock).toHaveBeenCalledWith("unison-macos-20261124-102030.json");
    expect(writeSettingsFileMock).toHaveBeenCalledWith(
      "/tmp/unison-settings.json",
      '{"schema":"unison-settings"}',
    );
    expect(await screen.findByText(/saved to \/tmp\/unison-settings.json/)).toBeTruthy();
  });

  it("writes nothing when the save dialog is closed", async () => {
    exportSettings.mockResolvedValue(
      create(ExportSettingsResponseSchema, {
        document: new TextEncoder().encode("{}"),
        fileName: "x.json",
      }),
    );
    pickSettingsTargetMock.mockResolvedValue(null);
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: "Export" }));

    expect(writeSettingsFileMock).not.toHaveBeenCalled();
  });

  it("shows the updates section with checks off by default", async () => {
    render(Settings);

    expect(await screen.findByText("Updates")).toBeTruthy();
    const automatic = screen.getByRole<HTMLInputElement>("checkbox", {
      name: /Check for updates automatically/,
    });
    expect(automatic.checked).toBe(false);
    const interval = screen.getByRole<HTMLSelectElement>("combobox", { name: "Check interval" });
    expect(interval.value).toBe("daily");
    expect(interval.hasAttribute("disabled")).toBe(true);
    expect(
      screen.getByRole<HTMLInputElement>("checkbox", { name: /Include beta releases/ }).checked,
    ).toBe(false);
  });

  it("turns the automatic checks on", async () => {
    render(Settings);

    const automatic = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Check for updates automatically/,
    });
    await fireEvent.click(automatic);

    expect(setConfigMock).toHaveBeenCalledWith({ enabled: true });
  });

  it("includes the beta releases on request", async () => {
    render(Settings);

    const beta = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: /Include beta releases/,
    });
    await fireEvent.click(beta);

    expect(setConfigMock).toHaveBeenCalledWith({ betaChannel: true });
  });

  it("switches the interval of the automatic checks", async () => {
    updater.snapshot = updaterSnapshot({
      config: { ...updaterSnapshot().config, enabled: true },
    });
    render(Settings);

    const interval = await screen.findByRole("combobox", { name: "Check interval" });
    await fireEvent.change(interval, { target: { value: "weekly" } });

    expect(setConfigMock).toHaveBeenCalledWith({ interval: "weekly" });
  });

  it("checks for an update on demand and reports it", async () => {
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: "Check now" }));

    expect(checkNowMock).toHaveBeenCalled();
    expect(await screen.findByText("Up to date")).toBeTruthy();
  });

  it("applies the updater settings of the file the user picked", async () => {
    const text = JSON.stringify({
      schema: "unison-settings",
      format_version: 1,
      app: { desktop: { updates: { enabled: true, beta_channel: true, interval: "weekly" } } },
    });
    pickSettingsSourceMock.mockResolvedValue("/tmp/unison-settings.json");
    readSettingsFileMock.mockResolvedValue(text);
    importSettings.mockResolvedValue(
      create(ImportSettingsResponseSchema, { settings: settings() }),
    );
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: "Import" }));

    await waitFor(() =>
      expect(setConfigMock).toHaveBeenCalledWith({
        enabled: true,
        betaChannel: true,
        interval: "weekly",
      }),
    );
  });

  it("applies the settings of the file the user picked", async () => {
    const text = JSON.stringify({
      schema: "unison-settings",
      format_version: 1,
      core: { strip_tracking: false },
      app: { desktop: { theme: "dark", login_item: false } },
    });
    pickSettingsSourceMock.mockResolvedValue("/tmp/unison-settings.json");
    readSettingsFileMock.mockResolvedValue(text);
    importSettings.mockResolvedValue(
      create(ImportSettingsResponseSchema, { settings: settings() }),
    );
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: "Import" }));

    expect(importSettings).toHaveBeenCalledWith({ document: new TextEncoder().encode(text) });
    expect(await screen.findByText("The settings are imported.")).toBeTruthy();
  });

  it("reports the notes of a document of a newer app", async () => {
    pickSettingsSourceMock.mockResolvedValue("/tmp/unison-settings.json");
    readSettingsFileMock.mockResolvedValue('{"schema":"unison-settings","format_version":99}');
    importSettings.mockResolvedValue(
      create(ImportSettingsResponseSchema, {
        settings: settings(),
        fromNewerVersion: true,
        ignored: ["core.future_setting"],
      }),
    );
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: "Import" }));

    expect(await screen.findByText(/newer version of the app/)).toBeTruthy();
    expect(await screen.findByText(/core.future_setting/)).toBeTruthy();
  });

  it("imports nothing when the open dialog is closed", async () => {
    pickSettingsSourceMock.mockResolvedValue(null);
    render(Settings);

    await fireEvent.click(await screen.findByRole("button", { name: "Import" }));

    expect(importSettings).not.toHaveBeenCalled();
  });
});

/** connectedStatus returns the status of a running daemon. */
function connectedStatus() {
  return statusOf();
}
