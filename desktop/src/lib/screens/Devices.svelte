<script lang="ts">
  import {
    Path,
    Platform,
    Role,
    type Device,
    type MediatedPair,
  } from "../api/gen/unison/local/v1/local_pb";
  import Icon, { type IconName } from "../Icon.svelte";
  import { client } from "../api/client";
  import { confirmation, type Scope, type Side } from "../confirmation.svelte";
  import { daemon } from "../daemon.svelte";
  import DaemonState from "../DaemonState.svelte";
  import { errorText } from "../errors";
  import { forgetShareRecipient } from "../fileShareRecipients";
  import { t } from "../i18n";
  import { mediated } from "../mediated.svelte";
  import NetworkIssue from "../NetworkIssue.svelte";
  import Notice from "../Notice.svelte";
  import IntroduceDialog from "./IntroduceDialog.svelte";
  import { deviceNameKey } from "../platform";
  import { deviceProtocolIssue, unreachableDeviceIssue } from "../network";
  import {
    formatDateTime,
    formatTime,
    pathLabel,
    platformLabel,
    roleLabel,
    shortDeviceID,
  } from "../format";

  let { onAdd }: { /** Opens the screen that adds a device. */ onAdd?: () => void } = $props();

  const groups = $derived([
    {
      role: Role.PERSONAL,
      titleKey: "devices.personal" as const,
      devices: daemon.devices.filter((device) => device.role === Role.PERSONAL),
    },
    {
      role: Role.FRIENDS,
      titleKey: "devices.friends" as const,
      devices: daemon.devices.filter((device) => device.role === Role.FRIENDS),
    },
  ]);

  let chosen = $state<string | null>(null);
  // The first device is shown until the user picks another one, and a device
  // that disappears hands the detail over to the first one again.
  const selected = $derived(
    daemon.devices.find((device) => device.deviceId === chosen) ??
      groups.flatMap((group) => group.devices)[0],
  );

  /** platformIcon picks the symbol of the kind of computer or phone. */
  function platformIcon(device: Device): IconName {
    if (device.role === Role.FRIENDS) {
      return "person";
    }
    switch (device.platform) {
      case Platform.ANDROID:
        return "phone";
      case Platform.WINDOWS:
        return "desktop";
      case Platform.LINUX:
        return "laptop";
      default:
        return "laptop";
    }
  }

  function statusText(device: Device): string {
    if (device.online) {
      return t("common.online");
    }
    return device.unreachable ? t("common.notReachable") : t("common.offline");
  }

  function select(device: Device): void {
    chosen = device.deviceId;
    editing = null;
    revoking = null;
    notice = null;
  }

  let editing = $state<string | null>(null);
  let draftName = $state("");
  let revoking = $state<string | null>(null);
  let notice = $state<{ kind: "info" | "error"; text: string } | null>(null);
  let busy = $state(false);

  function beginRename(device: Device): void {
    editing = device.deviceId;
    draftName = device.name;
    revoking = null;
    notice = null;
  }

  function cancelRename(): void {
    editing = null;
    draftName = "";
  }

  async function runBusy(
    fallbackError: string,
    action: () => Promise<string | null>,
  ): Promise<void> {
    busy = true;
    notice = null;
    try {
      const info = await action();
      if (info) {
        notice = { kind: "info", text: info };
      }
    } catch (error) {
      notice = { kind: "error", text: errorText(error, fallbackError) };
    } finally {
      busy = false;
    }
  }

  async function rename(device: Device): Promise<void> {
    const name = draftName.trim();
    if (!name) {
      notice = { kind: "error", text: t("devices.renameEmpty") };
      return;
    }
    await runBusy(t("devices.renameFailed"), async () => {
      await client.renameDevice({ deviceId: device.deviceId, name });
      editing = null;
      await daemon.refresh();
      return t("devices.renamed", { name });
    });
  }

  /** Switches of the confirmation flags, in the order of the grid. */
  const flags: { side: Side; scope: Scope }[] = [
    { side: "local", scope: "clipboard" },
    { side: "local", scope: "files" },
    { side: "peer", scope: "clipboard" },
    { side: "peer", scope: "files" },
  ];

  /** flagLabel names one switch for a screen reader. */
  function flagLabel(device: Device, side: Side, scope: Scope): string {
    const name = device.name || t("common.theDevice");
    const fromName = device.name || t("common.theDeviceGenitive");
    if (side === "local") {
      return t(scope === "clipboard" ? "devices.allowLocalClipboard" : "devices.allowLocalFiles", {
        name: fromName,
      });
    }
    return t(scope === "clipboard" ? "devices.allowPeerClipboard" : "devices.allowPeerFiles", {
      name,
    });
  }

  /** allowed reports a switch that lets an item through without confirmation. */
  function allowed(device: Device, scope: Scope, side: Side): boolean {
    return !confirmation.require(device, scope, side);
  }

  async function setConfirmation(
    device: Device,
    scope: Scope,
    side: Side,
    require: boolean,
  ): Promise<void> {
    notice = null;
    const failure = await confirmation.set(device.deviceId, scope, side, require);
    if (!failure) {
      return;
    }
    notice = { kind: "error", text: failure };
  }

  /** remoteLabel names the permission switch for a screen reader. */
  function remoteLabel(device: Device): string {
    return t("devices.allowRemote", { name: device.name || t("common.theDevice") });
  }

  async function setRemoteAllowed(device: Device, allow: boolean): Promise<void> {
    notice = null;
    const failure = await confirmation.setRemoteAllowed(device.deviceId, allow);
    if (!failure) {
      return;
    }
    notice = { kind: "error", text: failure };
  }

  let automaticBusy = $state<string[]>([]);
  let automaticChanged = $state<Record<string, boolean>>({});

  /** automaticUpdateEnabled reports the switch the user set last, or the device one. */
  function automaticUpdateEnabled(device: Device): boolean {
    const changed = automaticChanged[device.deviceId];
    return changed !== undefined ? changed : device.automaticClipboardUpdateEnabled;
  }

  function clearAutomaticChanged(id: string): void {
    if (!(id in automaticChanged)) {
      return;
    }
    const rest = { ...automaticChanged };
    delete rest[id];
    automaticChanged = rest;
  }

  async function setAutomaticUpdate(device: Device, enabled: boolean): Promise<void> {
    const id = device.deviceId;
    if (automaticBusy.includes(id)) {
      return;
    }
    notice = null;
    automaticBusy = [...automaticBusy, id];
    automaticChanged = { ...automaticChanged, [id]: enabled };
    try {
      await client.setDeviceAutomaticClipboardUpdate({ deviceId: id, enabled });
    } catch (error) {
      clearAutomaticChanged(id);
      automaticBusy = automaticBusy.filter((current) => current !== id);
      notice = {
        kind: "error",
        text: errorText(error, t("devices.automaticClipboardUpdateFailed")),
      };
      return;
    }
    // The new value shows while the status reloads; then the status is the
    // source again, so a change made elsewhere shows too.
    try {
      await daemon.refresh();
    } finally {
      clearAutomaticChanged(id);
      automaticBusy = automaticBusy.filter((current) => current !== id);
    }
  }

  /** reconnect asks the daemon to dial an offline device again. */
  async function reconnect(device: Device): Promise<void> {
    await runBusy(t("devices.reconnectFailed"), async () => {
      await client.retryDevice({ deviceId: device.deviceId });
      return t("devices.reconnecting", { name: device.name || t("common.theDeviceGenitive") });
    });
  }

  async function revoke(device: Device): Promise<void> {
    await runBusy(t("devices.revokeFailed"), async () => {
      await client.revokeDevice({ deviceId: device.deviceId });
      forgetShareRecipient(daemon.deviceID, device.deviceId);
      revoking = null;
      await daemon.refresh();
      return t("devices.revoked", { name: device.name || t("common.theDeviceGenitive") });
    });
  }

  /** restore clears the inactivity restriction and reloads the device state. */
  async function restore(device: Device): Promise<void> {
    await runBusy(t("devices.restoreFailed"), async () => {
      await client.restoreDevice({ deviceId: device.deviceId });
      await daemon.refresh();
      return t("devices.restored", { name: device.name || t("common.theDeviceGenitive") });
    });
  }

  /** Devices this one can be introduced to: online and able to take part. */
  function partnersOf(device: Device): Device[] {
    return daemon.devices.filter(
      (other) => other.online && other.supportsMediatedPair && other.deviceId !== device.deviceId,
    );
  }

  const selectedPartners = $derived(selected ? partnersOf(selected) : []);

  // The dialog stays with the device it was opened from, so another click in
  // the list does not move a running exchange to another device.
  let introducing = $state(false);
  let introduceFrom = $state<string | null>(null);
  let initialPartnerID = $state("");
  let initialSessionID = $state<string | null>(null);

  const introducingDevice = $derived(
    daemon.devices.find((device) => device.deviceId === introduceFrom) ?? null,
  );
  const dialogPartners = $derived(introducingDevice ? partnersOf(introducingDevice) : []);

  function beginIntroduce(device: Device): void {
    const running = mediated.outgoing.find((pair) => otherEnd(pair, device) !== null);
    const partnerID = running ? otherEnd(running, device) : null;
    const partners = partnersOf(device);
    const partner =
      partners.find((current) => current.deviceId === partnerID) ?? partners[0] ?? null;
    introducing = true;
    introduceFrom = device.deviceId;
    initialPartnerID = partnerID ?? partner?.deviceId ?? "";
    initialSessionID = running?.sessionId ?? null;
    mediated.clearNotice();
  }

  /** otherEnd returns the device a mediator exchange introduces besides this
   * one, absent when the exchange does not involve it. */
  function otherEnd(pair: MediatedPair, device: Device): string | null {
    if (pair.peerA?.deviceId === device.deviceId) {
      return pair.peerB?.deviceId ?? null;
    }
    if (pair.peerB?.deviceId === device.deviceId) {
      return pair.peerA?.deviceId ?? null;
    }
    return null;
  }

  /** runningExchange reports a mediator exchange this device takes part in. */
  function runningExchange(device: Device): boolean {
    return mediated.outgoing.some((pair) => otherEnd(pair, device) !== null);
  }

  function closeIntroduce(): void {
    introducing = false;
    introduceFrom = null;
    initialPartnerID = "";
    initialSessionID = null;
    mediated.clearNotice();
  }
</script>

{#if !daemon.connected}
  <DaemonState message={t("devices.daemonNotRunning")} />
{:else}
  <div class="devices">
    <section class="column" aria-label={t("devices.deviceListAria")}>
      <div class="column-head">
        <span class="column-title">{t("devices.pairedDevices")}</span>
        {#if onAdd}
          <button
            class="icon-button"
            type="button"
            aria-label={t("devices.addDeviceAria")}
            title={t("devices.addDeviceAria")}
            onclick={onAdd}
          >
            <Icon name="plus" stroke={1.6} />
          </button>
        {/if}
      </div>

      <div class="scroll">
        <h3 class="group-title">{t(deviceNameKey())}</h3>
        <div class="entry self">
          <span class="avatar"><Icon name="laptop" size={20} stroke={1.2} /></span>
          <span class="text">
            <strong>{daemon.deviceName}</strong>
            <span class="mono sub">{shortDeviceID(daemon.deviceID)}</span>
          </span>
        </div>

        {#each groups as group (group.role)}
          <h3 class="group-title">
            {t(group.titleKey)} <span class="count">{group.devices.length}</span>
          </h3>
          {#if group.devices.length === 0}
            <p class="placeholder">
              {group.role === Role.PERSONAL ? t("devices.noPersonal") : t("devices.noFriends")}
            </p>
          {:else}
            <ul>
              {#each group.devices as device (device.deviceId)}
                <li>
                  <button
                    type="button"
                    class="entry"
                    class:selected={selected?.deviceId === device.deviceId}
                    aria-current={selected?.deviceId === device.deviceId ? "true" : undefined}
                    onclick={() => select(device)}
                  >
                    <span class="avatar" class:dim={!device.online}>
                      <Icon name={platformIcon(device)} size={20} stroke={1.2} />
                    </span>
                    <span class="text">
                      <strong>{device.name || t("common.unnamedDevice")}</strong>
                      <span class="sub">
                        {platformLabel(
                          device.platform,
                        )}{#if device.online && pathLabel(device.path)}
                          · {pathLabel(
                            device.path,
                          )}{:else if !device.online && device.lastSeenAtUnixMs}
                          · {t("devices.seen", {
                            time: formatTime(device.lastSeenAtUnixMs),
                          })}{/if}
                      </span>
                    </span>
                    <span class="entry-side">
                      {#if device.restricted}
                        <span class="badge confirm">{t("devices.restricted")}</span>
                      {/if}
                      <span
                        class="status"
                        class:online={device.online}
                        class:unreachable={device.unreachable && !device.online}
                      >
                        {statusText(device)}
                      </span>
                    </span>
                  </button>
                </li>
              {/each}
            </ul>
          {/if}
        {/each}
      </div>
    </section>

    <section class="detail" aria-label={t("devices.deviceDetailsAria")}>
      <Notice {notice} />

      {#if !selected}
        <div class="state">
          <span class="hero-icon"><Icon name="devices" size={34} stroke={1} /></span>
          <p>{t("devices.noPaired")}</p>
          <p class="muted">{t("devices.pairHint")}</p>
          {#if onAdd}
            <button class="button primary large" type="button" onclick={onAdd}>
              {t("common.addDevice")}
            </button>
          {/if}
        </div>
      {:else}
        {@const device = selected}
        <header class="hero">
          <span class="hero-icon"><Icon name={platformIcon(device)} size={34} stroke={0.9} /></span>
          <div class="hero-text">
            {#if editing === device.deviceId}
              <div class="rename">
                <input
                  type="text"
                  aria-label={t("devices.newDeviceNameAria")}
                  bind:value={draftName}
                  maxlength="128"
                  onkeydown={(event) => {
                    if (event.key === "Enter") void rename(device);
                    if (event.key === "Escape") cancelRename();
                  }}
                />
                <button
                  class="button primary"
                  type="button"
                  onclick={() => void rename(device)}
                  disabled={busy}
                >
                  {t("common.save")}
                </button>
                <button class="button" type="button" onclick={cancelRename} disabled={busy}>
                  {t("common.cancel")}
                </button>
              </div>
            {:else}
              <h2>{device.name || t("common.unnamedDevice")}</h2>
            {/if}
            <span class="hero-status">
              <span
                class="dot"
                class:online={device.online}
                class:error={device.unreachable && !device.online}
                class:hollow={!device.online && !device.unreachable}
              ></span>
              {statusText(device)}{#if device.online && pathLabel(device.path)}
                · {pathLabel(device.path)}{/if}
            </span>
          </div>
        </header>

        {#if device.unreachable && !device.online}
          {@const issue = unreachableDeviceIssue(device)}
          {#if issue}
            <NetworkIssue summary={issue.summary} hint={issue.hint} details={issue.details} />
          {/if}
        {/if}

        {#if device.protocolNewer || device.protocolOlder}
          {@const protocolIssue = deviceProtocolIssue(device)}
          {#if protocolIssue}
            <NetworkIssue summary={protocolIssue.summary} hint={protocolIssue.hint} />
          {/if}
        {/if}

        {#if device.restricted}
          <div class="panel restricted">
            <h3>{t("devices.restrictedTitle")}</h3>
            <p>
              {t("devices.restrictedHint", {
                name: device.name || t("common.theDevice"),
              })}
            </p>
            <div class="toolbar">
              <button
                class="button primary"
                type="button"
                onclick={() => void restore(device)}
                disabled={busy}
              >
                {t("devices.restore")}
              </button>
            </div>
          </div>
        {/if}

        {#if introducing && introducingDevice}
          <IntroduceDialog
            device={introducingDevice}
            partners={dialogPartners}
            {initialPartnerID}
            {initialSessionID}
            onClose={closeIntroduce}
          />
        {/if}

        {#if device.role === Role.PERSONAL}
          <div class="section" role="group" aria-label={t("devices.allowWithoutAsking")}>
            <h3 class="section-title">{t("devices.allowWithoutAsking")}</h3>
            <div class="list">
              {#each ["local", "peer"] as const as side (side)}
                {@const name = device.name || t("common.theDevice")}
                {@const fromName = device.name || t("common.theDeviceGenitive")}
                {@const onName = device.name || t("common.theDevicePrepositional")}
                <div class="form-row">
                  <span class="label">
                    {side === "local"
                      ? t("devices.onThisDeviceFrom", { name: fromName })
                      : t("devices.onDeviceFromThisDevice", { name: onName })}
                    {#if side === "peer" && !device.online}
                      <small>{t("devices.changesWhileOnline", { name })}</small>
                    {/if}
                  </span>
                  {#each flags.filter((flag) => flag.side === side) as flag (`${flag.side}:${flag.scope}`)}
                    {@const isAllowed = allowed(device, flag.scope, flag.side)}
                    <label class="switch-cell">
                      <span>
                        {flag.scope === "clipboard"
                          ? t("common.clipboard")
                          : t("format.kind.files")}
                      </span>
                      <input
                        class="switch"
                        type="checkbox"
                        aria-label={flagLabel(device, flag.side, flag.scope)}
                        title={flagLabel(device, flag.side, flag.scope)}
                        checked={isAllowed}
                        disabled={confirmation.isBusy(device.deviceId, flag.scope, flag.side) ||
                          (flag.side === "peer" && !device.online)}
                        onchange={(event) =>
                          void setConfirmation(
                            device,
                            flag.scope,
                            flag.side,
                            !event.currentTarget.checked,
                          )}
                      />
                      <small class="switch-state">
                        {isAllowed ? t("devices.allowed") : t("devices.asks")}
                      </small>
                    </label>
                  {/each}
                </div>
              {/each}
              <div class="form-row">
                <span class="label">
                  {remoteLabel(device)}
                  <small>{t("devices.allowRemoteHint")}</small>
                </span>
                <input
                  class="switch"
                  type="checkbox"
                  aria-label={remoteLabel(device)}
                  checked={confirmation.remoteAllowed(device)}
                  disabled={confirmation.isRemoteBusy(device.deviceId)}
                  onchange={(event) => void setRemoteAllowed(device, event.currentTarget.checked)}
                />
              </div>
            </div>
            <p class="section-footer">{t("devices.promptFooter")}</p>
          </div>

          <div class="section">
            <h3 class="section-title">{t("common.clipboard")}</h3>
            <div class="list">
              <div class="form-row">
                <span class="label">
                  {t("devices.automaticClipboardUpdate")}
                  <small>
                    {t("devices.automaticClipboardUpdateHint", {
                      name: device.name || t("common.theDevice"),
                    })}
                  </small>
                </span>
                <input
                  class="switch"
                  type="checkbox"
                  aria-label={t("devices.automaticClipboardUpdate")}
                  title={t("devices.automaticClipboardUpdate")}
                  checked={automaticUpdateEnabled(device)}
                  disabled={automaticBusy.includes(device.deviceId)}
                  onchange={(event) => void setAutomaticUpdate(device, event.currentTarget.checked)}
                />
              </div>
            </div>
          </div>
        {/if}

        <div class="section">
          <h3 class="section-title">{t("common.details")}</h3>
          <dl class="list">
            <div class="form-row">
              <dt class="label">{t("devices.role")}</dt>
              <dd>{roleLabel(device.role)}</dd>
            </div>
            <div class="form-row">
              <dt class="label">{t("devices.system")}</dt>
              <dd>{platformLabel(device.platform)}</dd>
            </div>
            {#if device.online && pathLabel(device.path)}
              <div class="form-row">
                <dt class="label">{t("devices.path")}</dt>
                <dd>{pathLabel(device.path)}</dd>
              </div>
            {/if}
            <div class="form-row">
              <dt class="label">{t("devices.deviceID")}</dt>
              <dd class="mono">{shortDeviceID(device.deviceId)}</dd>
            </div>
            {#if device.addedAtUnixMs}
              <div class="form-row">
                <dt class="label">{t("devices.added")}</dt>
                <dd>{formatDateTime(device.addedAtUnixMs)}</dd>
              </div>
            {/if}
            {#if !device.online && device.lastSeenAtUnixMs}
              <div class="form-row">
                <dt class="label">{t("devices.lastSeen")}</dt>
                <dd>{formatTime(device.lastSeenAtUnixMs)}</dd>
              </div>
            {/if}
          </dl>
          {#if device.online && device.path === Path.BLUETOOTH}
            <p class="section-footer">{t("devices.bluetoothTextOnly")}</p>
          {/if}
        </div>

        {#if revoking === device.deviceId}
          <div class="panel revoke" role="alertdialog" aria-label={t("devices.revokeDialogAria")}>
            <p>
              {t("devices.revokeQuestion", {
                name: device.name || t("common.theDeviceLower"),
              })}
            </p>
            <div class="toolbar end">
              <button
                class="button"
                type="button"
                onclick={() => (revoking = null)}
                disabled={busy}
              >
                {t("common.cancel")}
              </button>
              <button
                class="button danger"
                type="button"
                onclick={() => void revoke(device)}
                disabled={busy}
              >
                {t("devices.revokeDevice")}
              </button>
            </div>
          </div>
        {:else if editing !== device.deviceId}
          <div class="toolbar">
            {#if !device.online}
              <button
                class="button"
                type="button"
                onclick={() => void reconnect(device)}
                disabled={busy}
              >
                {t("devices.reconnect")}
              </button>
            {/if}
            {#if !introducing && device.online && device.supportsMediatedPair && (selectedPartners.length > 0 || runningExchange(device))}
              <button class="button" type="button" onclick={() => beginIntroduce(device)}>
                {t("mediated.introduce")}
              </button>
            {/if}
            <button class="button" type="button" onclick={() => beginRename(device)}>
              {t("devices.rename")}
            </button>
            <button
              class="button danger"
              type="button"
              onclick={() => {
                revoking = device.deviceId;
                editing = null;
                notice = null;
              }}
            >
              {t("devices.revoke")}
            </button>
          </div>
        {/if}
      {/if}
    </section>
  </div>
{/if}

<style>
  .devices {
    display: flex;
    flex: 1;
    min-height: 0;
  }

  .column {
    display: flex;
    flex: 0 0 300px;
    flex-direction: column;
    min-height: 0;
    border-right: 1px solid var(--separator);
    background-color: var(--surface);
  }

  .column-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    height: 40px;
    padding: 0 8px 0 16px;
    border-bottom: 1px solid var(--separator);
  }

  .column-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--muted);
  }

  .scroll {
    flex: 1;
    padding: 4px 8px 12px;
    overflow-y: auto;
  }

  .group-title {
    margin: 12px 0 4px;
    padding: 0 8px;
    font-size: 11px;
    font-weight: 600;
    color: var(--muted);
  }

  .group-title .count {
    font-size: 11px;
  }

  ul {
    display: flex;
    flex-direction: column;
    gap: 2px;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .placeholder {
    padding: 6px 8px;
    font-size: 12px;
    color: var(--muted);
  }

  .entry {
    display: flex;
    align-items: center;
    gap: 10px;
    width: 100%;
    padding: 7px 8px;
    border: 0;
    border-radius: 8px;
    font: inherit;
    color: inherit;
    text-align: left;
    background: transparent;
    cursor: default;
  }

  button.entry:hover {
    background-color: var(--hover);
  }

  .entry.selected,
  .entry.selected:hover {
    background-color: var(--row-selected);
  }

  .entry:focus-visible {
    outline: 3px solid color-mix(in srgb, var(--accent) 45%, transparent);
    outline-offset: -2px;
  }

  .avatar {
    display: flex;
    flex: none;
    align-items: center;
    justify-content: center;
    width: 34px;
    height: 34px;
    border-radius: 9px;
    color: var(--secondary);
    background-color: var(--surface-soft);
  }

  .avatar.dim {
    color: var(--muted);
  }

  .text {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-width: 0;
  }

  .text strong {
    overflow: hidden;
    font-weight: 600;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .sub {
    overflow: hidden;
    font-size: 11px;
    color: var(--muted);
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .entry-side {
    display: flex;
    flex: none;
    flex-direction: column;
    align-items: flex-end;
    gap: 3px;
  }

  .status {
    flex: none;
    font-size: 11px;
    color: var(--muted);
  }

  .status.online {
    color: var(--online-text);
    font-weight: 500;
  }

  .status.unreachable {
    color: var(--danger);
    font-weight: 500;
  }

  .detail {
    display: flex;
    flex: 1;
    flex-direction: column;
    gap: 20px;
    min-width: 0;
    padding: 24px 28px 28px;
    overflow-y: auto;
  }

  .hero {
    display: flex;
    align-items: center;
    gap: 16px;
  }

  .hero-icon {
    display: flex;
    flex: none;
    align-items: center;
    justify-content: center;
    width: 60px;
    height: 60px;
    border-radius: 15px;
    color: var(--secondary);
    background-color: var(--surface);
    box-shadow:
      var(--box-shadow),
      0 1px 3px rgba(0, 0, 0, 0.08);
  }

  .hero-text {
    display: flex;
    flex: 1;
    flex-direction: column;
    gap: 3px;
    min-width: 0;
  }

  .hero-text h2 {
    font-size: 22px;
    font-weight: 700;
    letter-spacing: -0.01em;
  }

  .hero-status {
    display: flex;
    align-items: center;
    gap: 6px;
    color: var(--secondary);
  }

  .rename {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }

  .rename input {
    flex: 1 1 180px;
  }

  .switch-cell {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 12px;
    color: var(--secondary);
    white-space: nowrap;
  }

  .section .form-row {
    flex-wrap: wrap;
    row-gap: 6px;
  }

  .switch-cell + .switch-cell {
    margin-left: 10px;
  }

  dl {
    margin: 0;
  }

  dd {
    margin: 0;
    color: var(--secondary);
  }

  .revoke p {
    margin: 0;
  }

  .restricted h3 {
    color: var(--warn);
  }

  .restricted p {
    margin: 0;
    color: var(--secondary);
  }
</style>
