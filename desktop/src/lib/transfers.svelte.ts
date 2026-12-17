import { client } from "./api/client";
import {
  EventKind,
  TransferState,
  type Event as DaemonEvent,
  type Transfer,
} from "./api/gen/unison/local/v1/local_pb";
import { daemon } from "./daemon.svelte";
import { errorText } from "./errors";
import {
  reconcileShareRecipients,
  saveShareRecipients,
  setShareRecipientDraftObserver,
  type ShareRecipientDevice,
} from "./fileShareRecipients";
import { translate } from "./i18n";

/** Message for the user after an action of the screen. */
export interface TransferNotice {
  kind: "info" | "error";
  text: string;
}

/** States of a transfer that still runs. */
const ACTIVE_STATES: TransferState[] = [
  TransferState.PENDING,
  TransferState.OFFERED,
  TransferState.TRANSFERRING,
];

/** isActive reports a transfer that has not reached a final state. */
export function isActiveTransfer(transfer: Transfer): boolean {
  return ACTIVE_STATES.includes(transfer.state);
}

/**
 * TransferStore keeps the file transfers of the daemon. Every stage and every
 * progress report arrives as an event, so the store replaces the record of the
 * event in the list instead of reloading it.
 */
class TransferStore {
  /** Transfers of this device, newest first. */
  transfers = $state<Transfer[]>([]);
  /** A reload of the list is in flight. */
  loading = $state(false);
  /** Reason of the last failure of the list, absent when it works. */
  error = $state<string | null>(null);
  /** Message of the last action. */
  notice = $state<TransferNotice | null>(null);
  /** Files of the offer the user prepares. */
  picked = $state<string[]>([]);
  /** Devices of the offer the user prepares, device IDs. */
  targets = $state<string[]>([]);

  #started = false;
  #unsubscribe: (() => void) | null = null;
  #draftToken = 0;
  #draftReady = false;

  constructor() {
    setShareRecipientDraftObserver({
      onStatus: (devices, saved) => this.#reconcileDraft(devices, saved),
      onForget: (deviceId) => this.#forgetDraftTarget(deviceId),
    });
  }

  get active(): Transfer[] {
    return this.transfers.filter(isActiveTransfer);
  }

  get finished(): Transfer[] {
    return this.transfers.filter((transfer) => !isActiveTransfer(transfer));
  }

  /** eligibleTargets lists the checked recipients that are online now. */
  get eligibleTargets(): string[] {
    const online = new Set(
      daemon.devices
        .filter((device) => device.online && !device.revoked)
        .map((device) => device.deviceId),
    );
    return this.targets.filter((id) => online.has(id));
  }

  /** start follows the events of the daemon. */
  start(): void {
    if (this.#started) {
      return;
    }
    this.#started = true;
    this.#unsubscribe = daemon.onEvent((event) => this.#onEvent(event));
    void this.refresh();
  }

  /** stop releases the subscriptions of the store. */
  stop(): void {
    this.#started = false;
    this.#unsubscribe?.();
    this.#unsubscribe = null;
  }

  /** refresh reloads the list from the daemon. */
  async refresh(): Promise<void> {
    this.loading = true;
    try {
      const response = await client.listTransfers({});
      this.transfers = sortTransfers(response.transfers);
      this.error = null;
    } catch (error) {
      this.error = errorText(error, translate("transfers.loadFailed"));
    } finally {
      this.loading = false;
    }
  }

  /**
   * offer starts a new offer of the files. The files come from the file dialog
   * or from another app that shares them. The checkboxes are restored from the
   * confirmed selection once a usable daemon status is available.
   */
  offer(paths: string[]): void {
    if (paths.length === 0) {
      return;
    }
    this.picked = paths;
    this.targets = [];
    this.#draftReady = false;
    const token = ++this.#draftToken;
    this.#initializeFromCurrentStatus(token);
  }

  /** toggleTarget adds a device to the offer or takes it out. */
  toggleTarget(id: string): void {
    this.targets = this.targets.includes(id)
      ? this.targets.filter((candidate) => candidate !== id)
      : [...this.targets, id];
  }

  /** clearDraft drops the offer the user prepares without touching the saved
   * selection. */
  clearDraft(): void {
    this.#draftToken++;
    this.#draftReady = false;
    this.picked = [];
    this.targets = [];
  }

  /**
   * sendDraft confirms the prepared selection and sends the files to the
   * checked devices that are online. The confirmed selection is saved before
   * the daemon call, so a failed transfer keeps it, and the draft is dropped
   * only after the daemon took the offer from this draft.
   */
  async sendDraft(): Promise<void> {
    if (this.picked.length === 0 || !daemon.connected) {
      return;
    }
    const token = this.#draftToken;
    const localDeviceId = daemon.deviceID;
    const devices = daemon.devices;
    const paired = new Set(
      devices.filter((device) => !device.revoked).map((device) => device.deviceId),
    );
    const online = new Set(
      devices.filter((device) => device.online && !device.revoked).map((device) => device.deviceId),
    );
    const checked = this.targets.filter((id) => paired.has(id));
    const outgoing = checked.filter((id) => online.has(id));
    if (outgoing.length === 0) {
      return;
    }
    if (localDeviceId) {
      saveShareRecipients(localDeviceId, checked);
    }
    const paths = [...this.picked];
    if (await this.send(paths, outgoing)) {
      if (this.#draftToken === token) {
        this.clearDraft();
      }
    }
  }

  /** #initializeFromCurrentStatus restores the draft if the shell already has
   * a usable status; otherwise the draft waits for the next status snapshot. */
  #initializeFromCurrentStatus(token: number): void {
    if (token !== this.#draftToken || this.#draftReady || this.picked.length === 0) {
      return;
    }
    if (!daemon.connected || !daemon.deviceID) {
      return;
    }
    const saved = reconcileShareRecipients(daemon.deviceID, daemon.devices);
    this.#initializeSelection(daemon.devices, saved);
  }

  /** #initializeSelection checks the saved paired recipients including offline
   * ones, or every online paired recipient for a first share. */
  #initializeSelection(devices: readonly ShareRecipientDevice[], saved: string[] | null): void {
    if (saved !== null) {
      const paired = new Set(
        devices.filter((device) => !device.revoked).map((device) => device.deviceId),
      );
      this.targets = saved.filter((id) => paired.has(id));
    } else {
      this.targets = devices
        .filter((device) => device.online && !device.revoked)
        .map((device) => device.deviceId);
    }
    this.#draftReady = true;
  }

  /** #reconcileDraft prunes removed recipients and initializes a pending draft
   * once without resetting an initialized one. */
  #reconcileDraft(devices: readonly ShareRecipientDevice[], saved: string[] | null): void {
    if (this.picked.length === 0) {
      return;
    }
    if (!this.#draftReady) {
      this.#initializeSelection(devices, saved);
      return;
    }
    const paired = new Set(
      devices.filter((device) => !device.revoked).map((device) => device.deviceId),
    );
    const next = this.targets.filter((id) => paired.has(id));
    if (
      next.length !== this.targets.length ||
      next.some((id, index) => id !== this.targets[index])
    ) {
      this.targets = next;
    }
  }

  /** #forgetDraftTarget drops a revoked recipient from the open draft. */
  #forgetDraftTarget(deviceId: string): void {
    if (this.targets.includes(deviceId)) {
      this.targets = this.targets.filter((id) => id !== deviceId);
    }
  }

  /** send offers files to the given devices and reports whether the daemon
   * took the offer. */
  async send(paths: string[], deviceIds: string[], screenshot = false): Promise<boolean> {
    if (paths.length === 0) {
      return false;
    }
    this.notice = null;
    try {
      const response = await client.sendFiles({ paths, deviceIds, screenshot });
      for (const transfer of response.transfers) {
        this.#upsert(transfer);
      }
      this.notice = {
        kind: "info",
        text: translate("transfers.offersSent", { count: response.transfers.length }),
      };
      return true;
    } catch (error) {
      this.notice = {
        kind: "error",
        text: errorText(error, translate("transfers.sendFailed")),
      };
      return false;
    }
  }

  /** cancel stops a transfer. */
  async cancel(id: string): Promise<void> {
    this.notice = null;
    try {
      await client.cancelTransfer({ id });
    } catch (error) {
      this.notice = {
        kind: "error",
        text: errorText(error, translate("transfers.cancelFailed")),
      };
    }
  }

  /** accept takes an incoming offer. */
  async accept(id: string): Promise<void> {
    this.notice = null;
    try {
      await client.acceptTransfer({ id });
    } catch (error) {
      this.notice = {
        kind: "error",
        text: errorText(error, translate("transfers.acceptFailed")),
      };
    }
  }

  /** reject declines an incoming offer. */
  async reject(id: string): Promise<void> {
    this.notice = null;
    try {
      await client.rejectTransfer({ id });
    } catch (error) {
      this.notice = {
        kind: "error",
        text: errorText(error, translate("transfers.rejectFailed")),
      };
    }
  }

  #onEvent(event: DaemonEvent): void {
    switch (event.kind) {
      case EventKind.TRANSFER:
        if (event.transfer) {
          this.#upsert(event.transfer);
        }
        break;
      case EventKind.PEER_ONLINE:
        void this.refresh();
        break;
    }
  }

  /** #upsert stores the newest record of one transfer. */
  #upsert(transfer: Transfer): void {
    const known = this.transfers.some((current) => current.id === transfer.id);
    if (known) {
      this.transfers = this.transfers.map((current) =>
        current.id === transfer.id ? transfer : current,
      );
      return;
    }
    this.transfers = sortTransfers([transfer, ...this.transfers]);
  }
}

/** sortTransfers orders the transfers from the newest to the oldest. */
function sortTransfers(transfers: Transfer[]): Transfer[] {
  return [...transfers].sort((left, right) => Number(right.createdAtUnixMs - left.createdAtUnixMs));
}

/** transfers is the transfer state of the app. */
export const transfers = new TransferStore();
