import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen } from "@testing-library/svelte";
import {
  GetStatusResponseSchema,
  PairingCandidateSchema,
  Role,
} from "../api/gen/unison/local/v1/local_pb";
import { daemon } from "../daemon.svelte";
import { pairing } from "../pairing.svelte";
import AddDevice from "./AddDevice.svelte";

const START = Date.now();

beforeEach(() => {
  daemon.status = create(GetStatusResponseSchema, {
    running: true,
    deviceId: "self",
    deviceName: "This Mac",
  });
  daemon.error = null;
  pairing.window = null;
  pairing.qr = null;
  pairing.candidates = [];
  pairing.role = Role.PERSONAL;
  pairing.error = null;
  pairing.result = null;
  pairing.busy = false;
  pairing.dialing = null;
});

afterEach(() => {
  vi.restoreAllMocks();
  pairing.window = null;
  pairing.qr = null;
  pairing.candidates = [];
  pairing.result = null;
  pairing.error = null;
});

describe("add device screen", () => {
  it("selects the role and opens a pairing window", async () => {
    const open = vi.spyOn(pairing, "open").mockResolvedValue();

    render(AddDevice);
    await fireEvent.click(screen.getByRole("radio", { name: /Friends/ }));

    expect(pairing.role).toBe(Role.FRIENDS);

    await fireEvent.click(screen.getByRole("button", { name: "Open pairing window" }));

    expect(open).toHaveBeenCalledTimes(1);
  });

  it("extends, closes and pairs with a discovered candidate", async () => {
    const extend = vi.spyOn(pairing, "extend").mockResolvedValue();
    const close = vi.spyOn(pairing, "close").mockResolvedValue();
    const pairWith = vi.spyOn(pairing, "pairWith").mockResolvedValue();
    pairing.window = {
      role: Role.FRIENDS,
      addr: "192.0.2.5:5555",
      expiresAt: START + 180_000,
      openedAt: START,
    };
    pairing.candidates = [create(PairingCandidateSchema, { addr: "192.0.2.6:1234", txt: {} })];

    render(AddDevice);

    expect(screen.getByText("Friends")).toBeTruthy();
    expect(screen.getByText("Devices open for pairing")).toBeTruthy();

    await fireEvent.click(screen.getByRole("button", { name: "Compare code" }));
    expect(pairWith).toHaveBeenCalledWith("192.0.2.6:1234");

    await fireEvent.click(screen.getByRole("button", { name: "Extend for 3 minutes" }));
    expect(extend).toHaveBeenCalledTimes(1);

    await fireEvent.click(screen.getByRole("button", { name: "Close window" }));
    expect(close).toHaveBeenCalledTimes(1);
  });

  it("shows the error and the details of a failed exchange", async () => {
    pairing.error = "The pairing exchange could not be started.";
    pairing.result = {
      paired: false,
      message: "Could not reach the other device.",
      hint: "Use the same network.",
      details: "192.0.2.9:5555: timeout",
    };

    render(AddDevice);

    expect(screen.getByText("The pairing exchange could not be started.")).toBeTruthy();
    expect(screen.getByText("Could not reach the other device.")).toBeTruthy();
    expect(screen.getByText("Use the same network.")).toBeTruthy();
    await fireEvent.click(screen.getByText("Details"));
    expect(screen.getByText("192.0.2.9:5555: timeout")).toBeTruthy();
  });
});
