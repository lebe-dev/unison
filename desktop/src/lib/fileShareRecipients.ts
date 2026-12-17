/** A paired device as the share picker needs it. */
export interface ShareRecipientDevice {
  deviceId: string;
  online: boolean;
  revoked: boolean;
}

/** Observes preference cleanup for an open share draft. */
export interface ShareRecipientDraftObserver {
  /** Reconciles the draft with a complete running status snapshot. */
  onStatus(devices: readonly ShareRecipientDevice[], saved: string[] | null): void;
  /** Drops a device confirmed as locally removed or revoked. */
  onForget(deviceId: string): void;
}

/** Prefix of the localStorage key of one local device. */
export const SHARE_RECIPIENTS_KEY_PREFIX = "unison.fileShareRecipients.";

let draftObserver: ShareRecipientDraftObserver | null = null;

/** storageKey returns the preference key of the local device. */
export function shareRecipientsKey(localDeviceId: string): string {
  return `${SHARE_RECIPIENTS_KEY_PREFIX}${localDeviceId}`;
}

/** setShareRecipientDraftObserver registers the open draft to clean up. */
export function setShareRecipientDraftObserver(observer: ShareRecipientDraftObserver | null): void {
  draftObserver = observer;
}

/** normalize sorts and removes duplicates of recipient IDs. */
function normalize(ids: Iterable<string>): string[] {
  return [...new Set(ids)].sort();
}

/** sameIds reports whether two normalized lists are equal. */
function sameIds(left: string[], right: string[]): boolean {
  return left.length === right.length && left.every((id, index) => id === right[index]);
}

/**
 * loadShareRecipients reads the saved selection. Absent, malformed and
 * unreadable records are unknown, while an empty list is a saved empty set.
 */
export function loadShareRecipients(localDeviceId: string): string[] | null {
  if (!localDeviceId || typeof localStorage === "undefined") {
    return null;
  }
  try {
    const raw = localStorage.getItem(shareRecipientsKey(localDeviceId));
    if (raw === null) {
      return null;
    }
    const parsed: unknown = JSON.parse(raw);
    if (
      !Array.isArray(parsed) ||
      !parsed.every((value): value is string => typeof value === "string" && value.length > 0)
    ) {
      return null;
    }
    return normalize(parsed);
  } catch {
    return null;
  }
}

/** saveShareRecipients stores the selection, ignoring a broken storage. */
export function saveShareRecipients(localDeviceId: string, ids: Iterable<string>): void {
  if (!localDeviceId || typeof localStorage === "undefined") {
    return;
  }
  try {
    localStorage.setItem(shareRecipientsKey(localDeviceId), JSON.stringify(normalize(ids)));
  } catch {
    // A broken storage must not block an explicit send.
  }
}

/**
 * reconcileShareRecipients intersects a saved selection with paired,
 * non-revoked devices and writes the cleaned set back when it changed. A saved
 * empty set stays stored as an empty list. An absent or malformed record stays
 * unknown and is not created here.
 */
export function reconcileShareRecipients(
  localDeviceId: string,
  devices: readonly ShareRecipientDevice[],
): string[] | null {
  const stored = loadShareRecipients(localDeviceId);
  if (stored === null) {
    return null;
  }
  const paired = new Set(
    devices.filter((device) => !device.revoked).map((device) => device.deviceId),
  );
  const cleaned = normalize(stored.filter((id) => paired.has(id)));
  if (!sameIds(stored, cleaned)) {
    saveShareRecipients(localDeviceId, cleaned);
  }
  return cleaned;
}

/**
 * observeShareRecipientStatus applies a complete running status snapshot. It
 * cleans durable storage and every open draft; a stopped or failed status is
 * not passed here and leaves both unchanged.
 */
export function observeShareRecipientStatus(
  localDeviceId: string,
  devices: readonly ShareRecipientDevice[],
): void {
  if (!localDeviceId) {
    return;
  }
  const saved = reconcileShareRecipients(localDeviceId, devices);
  draftObserver?.onStatus(devices, saved);
}

/** forgetShareRecipient removes one device after a confirmed local revoke. */
export function forgetShareRecipient(localDeviceId: string, deviceId: string): void {
  if (localDeviceId) {
    const stored = loadShareRecipients(localDeviceId);
    if (stored !== null && stored.includes(deviceId)) {
      saveShareRecipients(
        localDeviceId,
        stored.filter((id) => id !== deviceId),
      );
    }
  }
  draftObserver?.onForget(deviceId);
}
