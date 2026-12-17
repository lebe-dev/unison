import {
  BluetoothAdapter,
  BluetoothPermission,
  type BluetoothState,
} from "./api/gen/unison/local/v1/local_pb";
import type { MessageKey } from "./i18n";
import { isMac, isWindows } from "./platform";

/** How the Bluetooth path of the daemon looks to the user. */
export interface BluetoothView {
  /** The daemon has a Bluetooth backend for this system. */
  supported: boolean;
  /** The state needs an action of the user before the path can run. */
  blocked: boolean;
  /** Short name of the state. */
  state: MessageKey;
  /** What the user can do about the state, or how the path behaves. */
  hint: MessageKey;
  /** Explanation of the daemon for a backend that cannot start, empty
   * otherwise. */
  detail: string;
}

/** bluetoothView maps the state of the daemon to the texts of the screen. A
 * daemon without a Bluetooth state counts as one without a backend. */
export function bluetoothView(
  bluetooth: BluetoothState | undefined,
  userAgent: string = navigator.userAgent,
): BluetoothView {
  if (!bluetooth?.supported) {
    return view(
      false,
      true,
      "settings.bluetoothState.unsupported",
      "settings.bluetoothHint.unsupported",
    );
  }
  if (bluetooth.permission === BluetoothPermission.DENIED) {
    return view(true, true, "settings.bluetoothState.permission", permissionHint(userAgent));
  }
  if (bluetooth.adapter === BluetoothAdapter.OFF) {
    return view(
      true,
      true,
      "settings.bluetoothState.adapterOff",
      "settings.bluetoothHint.adapterOff",
    );
  }
  if (bluetooth.detail) {
    return {
      ...view(
        true,
        true,
        "settings.bluetoothState.unavailable",
        "settings.bluetoothHint.unavailable",
      ),
      detail: bluetooth.detail,
    };
  }
  if (bluetooth.enabled) {
    return view(true, false, "settings.bluetoothState.on", "settings.bluetoothHint.on");
  }
  return view(true, false, "settings.bluetoothState.off", "settings.bluetoothHint.off");
}

/** view builds a view without a detail. */
function view(
  supported: boolean,
  blocked: boolean,
  state: MessageKey,
  hint: MessageKey,
): BluetoothView {
  return { supported, blocked, state, hint, detail: "" };
}

/** permissionHint names the place where the system asks for Bluetooth access. */
function permissionHint(userAgent: string): MessageKey {
  if (isMac(userAgent)) {
    return "settings.bluetoothHint.permissionMac";
  }
  if (isWindows(userAgent)) {
    return "settings.bluetoothHint.permissionWindows";
  }
  return "settings.bluetoothHint.permission";
}
