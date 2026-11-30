<script lang="ts">
  import { Path } from "./api/gen/unison/local/v1/local_pb";
  import { bluetoothView } from "./bluetooth";
  import { daemon } from "./daemon.svelte";
  import { t } from "./i18n";

  const reason = $derived(daemon.offlineReason);

  const bluetoothPeers = $derived(
    daemon.devices.filter((device) => device.online && device.path === Path.BLUETOOTH).length,
  );

  // Show the Bluetooth path state in the sidebar while the switch is on so the
  // user can see whether the radio is ready, actively connected, or blocked.
  const bluetoothStatus = $derived.by(() => {
    const state = daemon.bluetooth;
    if (!state?.enabled) {
      return null;
    }
    const view = bluetoothView(state);
    if (view.blocked) {
      return { blocked: true, active: false, text: t(view.state) };
    }
    if (bluetoothPeers > 0) {
      return {
        blocked: false,
        active: true,
        text: t("daemon.bluetoothConnected", { count: bluetoothPeers }),
      };
    }
    return { blocked: false, active: false, text: t("daemon.bluetoothReady") };
  });

  async function install(): Promise<void> {
    await daemon.install();
  }
</script>

<div class="connection">
  <span class="dot" class:online={daemon.connected} class:error={daemon.failed}></span>
  <span class="title">
    {#if daemon.connected}
      {t("daemon.status", { version: daemon.status?.version ?? "" })}
    {:else if daemon.loading}
      {t("daemon.connecting")}
    {:else}
      {t("daemon.offline")}
    {/if}
  </span>
  {#if daemon.connected}
    <span class="detail">
      {t("daemon.devicesOnline", {
        online: daemon.onlinePeers,
        total: daemon.devices.length,
      })}
    </span>
  {/if}
  {#if bluetoothStatus}
    {#if bluetoothStatus.blocked}
      <span class="reason">{bluetoothStatus.text}</span>
    {:else}
      <span class="detail bt" class:bt-active={bluetoothStatus.active}>
        <span class="bt-dot" class:active={bluetoothStatus.active}></span>
        {bluetoothStatus.text}
      </span>
    {/if}
  {/if}
  {#if daemon.installMissing}
    <span class="reason">{t("daemon.installMissing")}</span>
  {:else if reason}
    <span class="reason">{reason}</span>
  {/if}
  {#if daemon.installable}
    <button
      class="button small action"
      type="button"
      disabled={daemon.installing}
      onclick={install}
    >
      {daemon.installing ? t("daemon.installing") : t("daemon.install")}
    </button>
  {/if}
  {#if daemon.installError}
    <span class="reason">{daemon.installError}</span>
  {/if}
</div>

<style>
  .detail {
    grid-column: 2;
    font-size: 11px;
    color: var(--muted);
  }

  .bt {
    display: inline-flex;
    align-items: center;
    gap: 5px;
  }

  .bt-active {
    color: var(--text);
  }

  .bt-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--muted);
    flex-shrink: 0;
  }

  .bt-dot.active {
    background: var(--accent, #2563eb);
  }

  .action {
    grid-column: 2;
    justify-self: start;
    margin-top: 2px;
  }
</style>
