import { ConnectError } from "@connectrpc/connect";
import { client } from "./api/client";
import {
  EventKind,
  PauseMode,
  type BluetoothState,
  type Device,
  type Event as DaemonEvent,
  type GetStatusResponse,
} from "./api/gen/unison/local/v1/local_pb";
import { updateTray, type PauseChoice } from "./tray";
import { daemonStatus, installDaemon, type DaemonStatus } from "./daemonStatus";
import { observeShareRecipientStatus } from "./fileShareRecipients";
import { deviceLabel } from "./format";
import { getLocale, translate } from "./i18n";

/** Times of the shell. */
const STATUS_INTERVAL = 5_000;
/** CONNECT_TIMEOUT is how long the shell waits for a daemon that is starting
 * before it tells the user that it is gone. */
const CONNECT_TIMEOUT = 10_000;
const CONNECT_INTERVAL = 300;
const RETRY_DELAY = 3_000;
const ACTIVITY_LIMIT = 5;
const FIVE_MINUTES = 5 * 60_000;
const ONE_HOUR = 60 * 60_000;

/**
 * DaemonStore keeps the state of the daemon for the shell. The status is
 * polled, because a pause changed by the tray or by a terminal does not
 * produce an event.
 */
class DaemonStore {
  #status = $state<GetStatusResponse | null>(null);
  /** Reason of the last failure, absent when the daemon answers. */
  error = $state<string | null>(null);
  /** State of the daemon as the app started it. */
  startup = $state<DaemonStatus>({ state: "offline", reason: null, install: "off" });
  /** Most recent daemon events, newest first. */
  activity = $state<DaemonEvent[]>([]);
  /** Most recent event that reported a peer with another protocol, absent when
   * no such event arrived. */
  peerIncompatible = $state<DaemonEvent | null>(null);
  /** An installation of the daemon is running. */
  installing = $state(false);
  /** Reason of the last failed installation, absent when it worked. */
  installError = $state<string | null>(null);
  /** The shell waits for a daemon that has not answered yet. */
  connecting = $state(false);

  #running = false;
  #waitToken = 0;
  #statusRequest = 0;
  #statusTimer: ReturnType<typeof setInterval> | null = null;
  #events = new Set<(event: DaemonEvent) => void>();
  #stream: AbortController | null = null;

  /** Last status of the daemon, absent when it does not answer. Every running
   * snapshot reconciles the file share recipients. */
  get status(): GetStatusResponse | null {
    return this.#status;
  }

  set status(value: GetStatusResponse | null) {
    this.#status = value;
    if (value?.running) {
      observeShareRecipientStatus(value.deviceId, value.devices);
    }
  }

  get connected(): boolean {
    return this.status?.running ?? false;
  }

  /** loading reports a first status that has not arrived yet. */
  get loading(): boolean {
    return this.status === null && (this.connecting || this.error === null);
  }

  /** failed reports a daemon that the app could not start. */
  get failed(): boolean {
    return !this.connected && this.startup.state === "failed";
  }

  /** offlineReason explains why the daemon does not answer, absent when it
   * runs or when the app knows no reason. */
  get offlineReason(): string | null {
    return this.failed ? this.startup.reason : null;
  }

  /** installable reports a daemon the app can install: the installation is
   * missing and the app has a copy of the daemon at hand. */
  get installable(): boolean {
    return !this.connected && this.startup.install === "available";
  }

  /** installMissing reports a missing installation that the app cannot repair
   * itself, because it has no copy of the daemon. */
  get installMissing(): boolean {
    return !this.connected && this.startup.install === "missing";
  }

  get deviceName(): string {
    return this.status?.deviceName ?? "Unison";
  }

  get deviceID(): string {
    return this.status?.deviceId ?? "";
  }

  get devices(): Device[] {
    return this.status?.devices ?? [];
  }

  /** bluetooth returns the state of the Bluetooth path, absent when the daemon
   * does not report one. */
  get bluetooth(): BluetoothState | undefined {
    return this.status?.bluetooth;
  }

  get onlinePeers(): number {
    return this.devices.filter((device) => device.online).length;
  }

  /** newerProtocolDevices lists paired devices that speak a newer protocol. */
  get newerProtocolDevices(): Device[] {
    return this.devices.filter((device) => device.protocolNewer);
  }

  /** olderProtocolDevices lists paired devices that speak an older protocol. */
  get olderProtocolDevices(): Device[] {
    return this.devices.filter((device) => device.protocolOlder);
  }

  /** protocolUpdateNeeded reports a device or event that speaks a newer
   * protocol than this app. */
  get protocolUpdateNeeded(): boolean {
    return this.newerProtocolDevices.length > 0 || (this.peerIncompatible?.protocolNewer ?? false);
  }

  /** peerProtocolOlder reports a device or event that speaks an older protocol
   * than this app. */
  get peerProtocolOlder(): boolean {
    return this.olderProtocolDevices.length > 0 || (this.peerIncompatible?.protocolOlder ?? false);
  }

  /** localNetworkBlocked reports a daemon that the system keeps off the local
   * network, so the other devices neither find it nor are found. */
  get localNetworkBlocked(): boolean {
    return this.connected && (this.status?.localNetworkBlocked ?? false);
  }

  /** manualClipboard reports a daemon that reads no clipboard, which is the
   * manual mode of a desktop without a reachable display. */
  get manualClipboard(): boolean {
    return this.connected && this.status?.clipboardBackend === "none";
  }

  /** clipboardNote explains why the daemon reads no clipboard, absent when the
   * daemon runs without a note. */
  get clipboardNote(): string {
    return this.status?.clipboardNote ?? "";
  }

  /** keystoreInFile reports secrets kept in plain files, because the system has
   * no keyring the daemon can unlock. */
  get keystoreInFile(): boolean {
    return this.connected && this.status?.keystoreBackend === "file";
  }

  get paused(): boolean {
    return this.status?.pause?.paused ?? false;
  }

  get pauseText(): string {
    if (!this.connected) {
      return translate("daemon.offline");
    }
    const pause = this.status?.pause;
    if (!pause?.paused) {
      return translate("daemon.pauseActive");
    }
    if (pause.indefinite) {
      return translate("daemon.pausePaused");
    }
    const until = new Date(Number(pause.untilUnixMs)).toLocaleTimeString(getLocale());
    return translate("daemon.pauseUntil", { time: until });
  }

  /** start loads the status and follows the events of the daemon. */
  async start(): Promise<void> {
    if (this.#running) {
      return;
    }
    this.#running = true;
    await this.#waitForDaemon();
    this.#statusTimer = setInterval(() => void this.refresh(), STATUS_INTERVAL);
    void this.#watch();
  }

  /** stop releases the subscriptions of the shell. */
  stop(): void {
    this.#running = false;
    this.#waitToken++;
    this.#statusRequest++;
    this.connecting = false;
    if (this.#statusTimer) {
      clearInterval(this.#statusTimer);
      this.#statusTimer = null;
    }
    this.#stream?.abort();
    this.#stream = null;
  }

  /** retry waits for the daemon again, as the user asked after a failure. */
  async retry(): Promise<void> {
    await this.#waitForDaemon();
  }

  /**
   * onEvent subscribes to the daemon events. The returned function removes the
   * subscription.
   */
  onEvent(handler: (event: DaemonEvent) => void): () => void {
    this.#events.add(handler);
    return () => {
      this.#events.delete(handler);
    };
  }

  /** refresh reloads the status of the daemon. A newer request wins, so a
   * late answer of an older one cannot overwrite newer devices or cleanup. */
  async refresh(): Promise<void> {
    const request = ++this.#statusRequest;
    try {
      const status = await client.getStatus({});
      if (request !== this.#statusRequest) {
        return;
      }
      this.status = status;
      this.error = null;
      this.installError = null;
      this.startup = { state: "running", reason: null, install: "off" };
    } catch (error) {
      if (request !== this.#statusRequest) {
        return;
      }
      this.status = null;
      this.error = messageOf(error);
      await this.#loadStart(request);
      if (request !== this.#statusRequest) {
        return;
      }
    }
    this.#syncTray();
  }

  /** install puts the daemon in place through one elevation and starts it. A
   * refused elevation leaves the system as it was. */
  async install(): Promise<void> {
    if (this.installing) {
      return;
    }
    this.installing = true;
    this.installError = null;
    try {
      await installDaemon();
    } catch (error) {
      this.installError = messageOf(error);
    } finally {
      this.installing = false;
      await this.refresh();
    }
  }

  /** setPause applies a pause choice and reloads the status. */
  async setPause(choice: PauseChoice): Promise<void> {
    try {
      switch (choice) {
        case "five_minutes":
          await client.setPause({ mode: PauseMode.UNTIL, untilUnixMs: until(FIVE_MINUTES) });
          break;
        case "one_hour":
          await client.setPause({ mode: PauseMode.UNTIL, untilUnixMs: until(ONE_HOUR) });
          break;
        case "indefinite":
          await client.setPause({ mode: PauseMode.INDEFINITE });
          break;
        case "off":
          await client.setPause({ mode: PauseMode.OFF });
          break;
        default: {
          const _exhaustive: never = choice;
          void _exhaustive;
        }
      }
    } catch (error) {
      this.error = messageOf(error);
    }
    await this.refresh();
  }

  /**
   * #waitForDaemon waits for a daemon that the shell is starting and reports
   * the failure only after the timeout, so the window does not claim a daemon
   * is gone while it is still on its way.
   */
  async #waitForDaemon(): Promise<void> {
    if (this.connecting) {
      return;
    }
    const token = ++this.#waitToken;
    this.connecting = true;
    const deadline = Date.now() + CONNECT_TIMEOUT;
    try {
      for (;;) {
        await this.refresh();
        if (this.connected || this.failed || token !== this.#waitToken) {
          return;
        }
        if (Date.now() >= deadline) {
          return;
        }
        await sleep(CONNECT_INTERVAL);
      }
    } finally {
      if (token === this.#waitToken) {
        this.connecting = false;
      }
    }
  }

  /** #loadStart reads why the app could not start the daemon. */
  async #loadStart(request: number): Promise<void> {
    try {
      const startup = await daemonStatus();
      if (request === this.#statusRequest) {
        this.startup = startup;
      }
    } catch (error) {
      // The state of an earlier status stays, because the command is the only
      // source of the reason and it is missing only outside the app window.
      console.warn("cannot read the state of the daemon", error);
    }
  }

  #syncTray(): void {
    const state = {
      connected: this.connected,
      onlinePeers: this.onlinePeers,
      paused: this.paused,
      devices: this.devices
        .filter((device) => device.online && !device.revoked)
        .map((device) => ({
          id: device.deviceId,
          name: deviceLabel(device),
        })),
    };
    void updateTray(state).catch((error: unknown) => {
      console.warn("cannot update the tray", error);
    });
  }

  async #watch(): Promise<void> {
    while (this.#running) {
      const controller = new AbortController();
      this.#stream = controller;
      try {
        for await (const response of client.watchEvents({}, { signal: controller.signal })) {
          const event = response.event;
          if (!event) {
            continue;
          }
          this.#record(event);
          if (
            event.kind === EventKind.PEER_ONLINE ||
            event.kind === EventKind.PEER_OFFLINE ||
            event.kind === EventKind.DEVICE_UPDATED ||
            event.kind === EventKind.PEER_UNREACHABLE ||
            event.kind === EventKind.BLUETOOTH
          ) {
            void this.refresh();
          }
        }
      } catch (error) {
        if (!this.#running) {
          return;
        }
        this.error = messageOf(error);
      } finally {
        if (this.#stream === controller) {
          this.#stream = null;
        }
      }
      if (!this.#running) {
        return;
      }
      await sleep(RETRY_DELAY);
    }
  }

  #record(event: DaemonEvent): void {
    if (event.kind === EventKind.PEER_INCOMPATIBLE) {
      this.peerIncompatible = event;
    }
    // A peer that comes online after the update no longer reports a newer
    // protocol, so its old event stops warning.
    if (
      event.kind === EventKind.PEER_ONLINE &&
      this.peerIncompatible?.deviceId === event.deviceId
    ) {
      this.peerIncompatible = null;
    }
    this.activity = [event, ...this.activity].slice(0, ACTIVITY_LIMIT);
    for (const handler of this.#events) {
      handler(event);
    }
  }
}

function until(offsetMs: number): bigint {
  return BigInt(Date.now() + offsetMs);
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function messageOf(error: unknown): string {
  if (error instanceof ConnectError) {
    return error.rawMessage;
  }
  if (error instanceof Error) {
    return error.message;
  }
  return String(error);
}

/** daemon is the state of the shell. */
export const daemon = new DaemonStore();
