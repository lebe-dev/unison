import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import {
  BluetoothAdapter,
  BluetoothPermission,
  BluetoothStateSchema,
  type BluetoothState,
} from "./api/gen/unison/local/v1/local_pb";
import { bluetoothView } from "./bluetooth";

const MAC = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)";
const WINDOWS = "Mozilla/5.0 (Windows NT 10.0; Win64; x64)";
const LINUX = "Mozilla/5.0 (X11; Linux x86_64)";

/** state is the Bluetooth state of a daemon with a working radio. */
function state(fields: Partial<Omit<BluetoothState, "$typeName">> = {}): BluetoothState {
  return create(BluetoothStateSchema, {
    supported: true,
    permission: BluetoothPermission.GRANTED,
    adapter: BluetoothAdapter.ON,
    ...fields,
  });
}

describe("bluetoothView", () => {
  it("counts a daemon without a state as one without a backend", () => {
    const view = bluetoothView(undefined, MAC);

    expect(view.supported).toBe(false);
    expect(view.blocked).toBe(true);
    expect(view.state).toBe("settings.bluetoothState.unsupported");
    expect(view.hint).toBe("settings.bluetoothHint.unsupported");
  });

  it("names the stored switch of a path that can run", () => {
    const on = bluetoothView(state({ enabled: true }), MAC);
    expect(on).toMatchObject({
      supported: true,
      blocked: false,
      state: "settings.bluetoothState.on",
      hint: "settings.bluetoothHint.on",
    });

    const off = bluetoothView(state({ enabled: false }), MAC);
    expect(off).toMatchObject({
      supported: true,
      blocked: false,
      state: "settings.bluetoothState.off",
      hint: "settings.bluetoothHint.off",
    });
  });

  it("asks for the permission where the system keeps it", () => {
    const denied = state({ permission: BluetoothPermission.DENIED });

    expect(bluetoothView(denied, MAC).hint).toBe("settings.bluetoothHint.permissionMac");
    expect(bluetoothView(denied, WINDOWS).hint).toBe("settings.bluetoothHint.permissionWindows");
    expect(bluetoothView(denied, LINUX).hint).toBe("settings.bluetoothHint.permission");
    expect(bluetoothView(denied, LINUX).blocked).toBe(true);
  });

  it("asks for the adapter when the radio is off", () => {
    const view = bluetoothView(state({ adapter: BluetoothAdapter.OFF }), MAC);

    expect(view.state).toBe("settings.bluetoothState.adapterOff");
    expect(view.hint).toBe("settings.bluetoothHint.adapterOff");
    expect(view.detail).toBe("");
  });

  it("prefers the permission and the adapter over a detail", () => {
    const denied = state({
      permission: BluetoothPermission.DENIED,
      detail: "the radio is unavailable",
    });
    expect(bluetoothView(denied, MAC).detail).toBe("");

    const off = state({ adapter: BluetoothAdapter.OFF, detail: "bluetooth is off" });
    expect(bluetoothView(off, MAC).detail).toBe("");
  });

  it("shows the detail of a backend that cannot start", () => {
    const view = bluetoothView(
      state({ enabled: true, detail: "the GATT server is unavailable" }),
      MAC,
    );

    expect(view.blocked).toBe(true);
    expect(view.state).toBe("settings.bluetoothState.unavailable");
    expect(view.hint).toBe("settings.bluetoothHint.unavailable");
    expect(view.detail).toBe("the GATT server is unavailable");
  });
});
