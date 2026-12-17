import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import {
  DeviceSchema,
  EventKind,
  EventSchema,
  FailureReason,
} from "./api/gen/unison/local/v1/local_pb";
import {
  deviceProtocolIssue,
  pairingFailure,
  quietWindowIssue,
  unreachableDeviceIssue,
} from "./network";

describe("pairingFailure", () => {
  it("explains an unreachable device in plain words and keeps the error as details", () => {
    const result = pairingFailure(
      create(EventSchema, {
        kind: EventKind.PAIRING_FAILED,
        failureReason: FailureReason.UNREACHABLE,
        error: "pairing: device is not reachable over the network: 192.168.1.2:4000: timeout",
      }),
    );

    expect(result.paired).toBe(false);
    expect(result.message).toBe("Could not reach the other device.");
    expect(result.hint).toMatch(/same network/);
    expect(result.details).toContain("192.168.1.2:4000: timeout");
  });

  it("keeps the daemon message of another failure", () => {
    const result = pairingFailure(
      create(EventSchema, { kind: EventKind.PAIRING_FAILED, error: "pairing: pairing rejected" }),
    );

    expect(result.message).toBe("pairing rejected");
    expect(result.details).toBeUndefined();
  });
});

describe("deviceProtocolIssue", () => {
  it("is absent for a device that speaks this protocol", () => {
    expect(deviceProtocolIssue(create(DeviceSchema, { name: "Pixel" }))).toBeNull();
    expect(
      deviceProtocolIssue(create(DeviceSchema, { name: "Pixel", protocolVersion: 1 })),
    ).toBeNull();
  });

  it("names a device that speaks a newer protocol and asks for an update", () => {
    const issue = deviceProtocolIssue(create(DeviceSchema, { name: "Pixel", protocolNewer: true }));

    expect(issue?.summary).toBe("Pixel speaks a newer protocol than this app.");
    expect(issue?.hint).toBe("Update Unison on this device to connect to it.");
    expect(issue?.details).toBeUndefined();
  });

  it("names a device that speaks an older protocol and asks to update that device", () => {
    const issue = deviceProtocolIssue(create(DeviceSchema, { name: "Pixel", protocolOlder: true }));

    expect(issue?.summary).toBe("Pixel speaks an older protocol than this app.");
    expect(issue?.hint).toBe("Update Unison on that device to connect to it.");
    expect(issue?.details).toBeUndefined();
  });
});

describe("unreachableDeviceIssue", () => {
  it("is absent for a device that answers", () => {
    expect(
      unreachableDeviceIssue(create(DeviceSchema, { name: "Pixel", online: true })),
    ).toBeNull();
    expect(unreachableDeviceIssue(create(DeviceSchema, { name: "Pixel" }))).toBeNull();
  });

  it("names the device and lists the addresses in the details", () => {
    const issue = unreachableDeviceIssue(
      create(DeviceSchema, {
        name: "Pixel",
        unreachable: true,
        unreachableSinceUnixMs: 1_700_000_000_000n,
        unreachableDetail: "192.168.1.2:4000: timeout\n100.64.0.2:4000: timeout",
      }),
    );

    expect(issue?.summary).toBe("Pixel does not answer.");
    expect(issue?.hint).toMatch(/turned off/);
    expect(issue?.details).toContain("192.168.1.2:4000: timeout");
    expect(issue?.details).toContain("100.64.0.2:4000: timeout");
    expect(issue?.details).toMatch(/^Not answering since /);
  });
});

describe("quietWindowIssue", () => {
  it("waits before it warns", () => {
    expect(quietWindowIssue(10_000, "0.0.0.0:5000")).toBeNull();
  });

  it("warns about a quiet network with the address in the details", () => {
    const issue = quietWindowIssue(45_000, "0.0.0.0:5000");

    expect(issue?.summary).toBe("No devices found on this network yet.");
    expect(issue?.details).toContain("45 seconds");
    expect(issue?.details).toContain("0.0.0.0:5000");
  });
});
