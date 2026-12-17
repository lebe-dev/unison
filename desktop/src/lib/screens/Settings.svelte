<script lang="ts">
  import { client } from "../api/client";
  import { EventKind, type Event as DaemonEvent } from "../api/gen/unison/local/v1/local_pb";
  import { bluetoothView } from "../bluetooth";
  import { daemon } from "../daemon.svelte";
  import DaemonState from "../DaemonState.svelte";
  import { errorText } from "../errors";
  import { history } from "../history.svelte";
  import { formatDateTime, shortDeviceID } from "../format";
  import { t, type MessageKey } from "../i18n";
  import Notice from "../Notice.svelte";
  import Tabs from "../Tabs.svelte";
  import { pickFolder } from "../files";
  import { loginItemStatus, setLoginItem, type LoginItem } from "../login";
  import { deviceNameKey } from "../platform";
  import { setSentryEnabled } from "../sentry";
  import {
    actions,
    bytesOf,
    conditions,
    kinds,
    megabytesOf,
    policyFromSettings,
    policyRequest,
    withCell,
    withRelay,
    type PolicyCell,
    type PolicyCondition,
    type PolicyKind,
    type PolicyTable,
  } from "../policy";
  import { PolicyAction } from "../api/gen/unison/local/v1/local_pb";
  import type { PauseChoice } from "../tray";
  import Spinner from "../Spinner.svelte";
  import {
    lifetimeText,
    parseLifetime,
    ttlFromSettings,
    ttlKinds,
    ttlRequest,
    type HistoryTTL,
    type TTLKind,
  } from "../ttl";
  import { appSectionOf, desktopSectionOf, isCheckInterval } from "../settingsFile";
  import {
    pickSettingsSource,
    pickSettingsTarget,
    readSettingsFile,
    writeSettingsFile,
  } from "../settingsFileIO";
  import JournalSettings from "./JournalSettings.svelte";
  import RelaySection from "./RelaySection.svelte";
  import { dashboard, DASHBOARD_LIMIT_OPTIONS, isDashboardLimit } from "../dashboard.svelte";
  import { privacy } from "../privacy.svelte";
  import { theme } from "../theme.svelte";
  import { updater } from "../updater.svelte";
  import type { CheckInterval } from "../updater";
  import Icon from "../Icon.svelte";
  import type { IconName } from "../icons";
  import type { Settings as SettingsMessage } from "../api/gen/unison/local/v1/local_pb";

  type TabID = "general" | "clipboard" | "files" | "network" | "privacy";

  const tabs: readonly { id: TabID; labelKey: MessageKey; icon: IconName }[] = [
    { id: "general", labelKey: "settings.tabGeneral", icon: "settings" },
    { id: "clipboard", labelKey: "settings.tabClipboard", icon: "clipboard" },
    { id: "files", labelKey: "settings.tabFiles", icon: "file" },
    { id: "network", labelKey: "settings.tabNetwork", icon: "devices" },
    { id: "privacy", labelKey: "settings.tabPrivacy", icon: "shield" },
  ];

  const updateIntervals: readonly { value: CheckInterval; labelKey: MessageKey }[] = [
    { value: "six_hours", labelKey: "settings.updatesSixHours" },
    { value: "daily", labelKey: "settings.updatesDaily" },
    { value: "weekly", labelKey: "settings.updatesWeekly" },
  ];

  const pauses: { choice: PauseChoice; labelKey: MessageKey }[] = [
    { choice: "five_minutes", labelKey: "settings.pause5" },
    { choice: "one_hour", labelKey: "settings.pause1h" },
    { choice: "indefinite", labelKey: "settings.pauseIndefinite" },
    { choice: "off", labelKey: "common.resume" },
  ];

  let name = $state("");
  let downloadsDir = $state("");
  let inactivityThreshold = $state(7n);
  let inactivityThresholdDraft = $state("7");
  let requireConfirmation = $state(false);
  let requireFileConfirmation = $state(false);
  let allowRemoteSettings = $state(true);
  let sentryEnabled = $state(false);
  let stripTracking = $state(true);
  let bluetoothEnabled = $state(false);
  let bluetoothPreferText = $state(true);
  let policy = $state<PolicyTable | null>(null);
  let ttl = $state<HistoryTTL | null>(null);
  let ttlDrafts = $state<Record<TTLKind, string>>({ text: "", image: "", files: "" });
  let login = $state<LoginItem | null>(null);
  let loginLoaded = $state(false);
  let loaded = $state(false);
  let busy = $state(false);
  let notice = $state<{ kind: "info" | "error"; text: string } | null>(null);
  let clock = $state(Date.now());
  let page = $state<"index" | "journal">("index");
  let activeTab = $state<TabID>("general");

  const tabItems = $derived(
    tabs.map((tab) => ({
      id: tab.id,
      label: t(tab.labelKey),
      icon: tab.icon,
      controls: "settings-panel",
    })),
  );

  const loginEnabled = $derived(
    login?.status === "enabled" || login?.status === "requires_approval",
  );

  const friendsOn = $derived(daemon.status?.friendsDiscovery?.on ?? false);

  const bluetooth = $derived(bluetoothView(daemon.bluetooth));

  const friendsLeft = $derived.by(() => {
    const until = Number(daemon.status?.friendsDiscovery?.untilUnixMs ?? 0n);
    if (!until) {
      return "";
    }
    const left = Math.max(0, until - clock);
    const minutes = Math.floor(left / 60_000);
    const seconds = Math.floor((left % 60_000) / 1000);
    return `${minutes}:${String(seconds).padStart(2, "0")}`;
  });

  const updateLastChecked = $derived.by(() => {
    const time = updater.config.lastCheckedUnixMs;
    return time ? formatDateTime(time) : t("settings.updatesNeverChecked");
  });

  const updateState = $derived.by((): string => {
    const status = updater.status;
    if (status.kind === "error") {
      return t("settings.updatesError", { message: status.message });
    }
    if (updater.available) {
      return t("settings.updatesAvailable", { version: updater.available.version });
    }
    if (status.kind === "up_to_date") {
      return t("settings.updatesUpToDate");
    }
    return "";
  });

  const loginHint = $derived.by((): MessageKey => {
    switch (login?.status) {
      case "enabled":
        return "settings.loginHint.enabled";
      case "requires_approval":
        return "settings.loginHint.requiresApproval";
      case "not_registered":
        return "settings.loginHint.notRegistered";
      case "not_found":
        return "settings.loginHint.notFound";
      case "unsupported":
        return "settings.loginHint.unsupported";
      default:
        return "settings.loginHint.default";
    }
  });

  $effect(() => {
    if (daemon.connected && !loaded) {
      void load();
    }
  });

  $effect(() => {
    if (!loginLoaded) {
      loginLoaded = true;
      void loadLogin();
    }
  });

  $effect(() => {
    const timer = setInterval(() => {
      clock = Date.now();
    }, 1000);
    return () => clearInterval(timer);
  });

  // The daemon reports every change of the stored switches and of the radio,
  // so the section follows a change made elsewhere without reloading the form.
  $effect(() => {
    return daemon.onEvent((event: DaemonEvent) => {
      if (event.kind !== EventKind.BLUETOOTH || !event.bluetooth || busy) {
        return;
      }
      bluetoothEnabled = event.bluetooth.enabled;
      bluetoothPreferText = event.bluetooth.preferText;
    });
  });

  async function loadLogin(): Promise<void> {
    try {
      login = await loginItemStatus();
    } catch {
      login = null;
    }
  }

  async function load(): Promise<boolean> {
    busy = true;
    try {
      const response = await client.getSettings({});
      name = response.settings?.deviceName ?? "";
      const threshold = response.settings?.inactivityThresholdDays ?? 0n;
      inactivityThreshold = threshold > 0n ? threshold : 7n;
      inactivityThresholdDraft = String(inactivityThreshold);
      requireConfirmation = response.settings?.requireConfirmation ?? false;
      requireFileConfirmation = response.settings?.requireFileConfirmation ?? false;
      allowRemoteSettings = response.settings?.allowRemoteSettings ?? true;
      downloadsDir = response.settings?.downloadsDir ?? "";
      dashboard.downloadsDir = downloadsDir;
      sentryEnabled = response.settings?.sentryEnabled ?? false;
      stripTracking = response.settings?.stripTracking ?? true;
      bluetoothEnabled = response.settings?.bluetoothEnabled ?? false;
      bluetoothPreferText = response.settings?.bluetoothPreferText ?? true;
      policy = policyFromSettings(response.settings);
      showTTL(ttlFromSettings(response.settings));
      loaded = true;
      notice = null;
      void syncSentry(sentryEnabled);
      return true;
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.loadFailed")) };
      return false;
    } finally {
      busy = false;
    }
  }

  async function saveName(): Promise<void> {
    const value = name.trim();
    if (!value) {
      notice = { kind: "error", text: t("settings.nameEmpty") };
      return;
    }
    busy = true;
    notice = null;
    try {
      const response = await client.renameDevice({ deviceId: daemon.deviceID, name: value });
      name = response.device?.name ?? value;
      await daemon.refresh();
      notice = { kind: "info", text: t("settings.nameSaved") };
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.nameFailed")) };
    } finally {
      busy = false;
    }
  }

  async function updateToggleSetting(
    patch: Record<string, boolean>,
    apply: (value: boolean) => void,
    readBack: (updated: SettingsMessage | undefined) => boolean | undefined,
    previous: boolean,
    value: boolean,
    errorKey: MessageKey,
    onApplied?: (confirmed: boolean) => Promise<void>,
  ): Promise<void> {
    apply(value);
    busy = true;
    notice = null;
    try {
      const response = await client.updateSettings(patch);
      const confirmed = readBack(response.settings) ?? value;
      apply(confirmed);
      await onApplied?.(confirmed);
    } catch (error) {
      apply(previous);
      notice = { kind: "error", text: errorText(error, t(errorKey)) };
    } finally {
      busy = false;
    }
  }

  /**
   * setConfirmation changes the default flag for devices paired from now on:
   * their clipboard items or file transfers wait for the user.
   */
  function setConfirmation(scope: "clipboard" | "files", value: boolean): Promise<void> {
    if (scope === "clipboard") {
      return updateToggleSetting(
        { requireConfirmation: value },
        (v) => (requireConfirmation = v),
        (s) => s?.requireConfirmation,
        requireConfirmation,
        value,
        "settings.confirmationFailed",
      );
    }
    return updateToggleSetting(
      { requireFileConfirmation: value },
      (v) => (requireFileConfirmation = v),
      (s) => s?.requireFileConfirmation,
      requireFileConfirmation,
      value,
      "settings.confirmationFailed",
    );
  }

  /**
   * setRemoteSettings lets the paired devices change the confirmation flags of
   * this device. Refusing it here blocks them for every device.
   */
  function setRemoteSettings(value: boolean): Promise<void> {
    return updateToggleSetting(
      { allowRemoteSettings: value },
      (v) => (allowRemoteSettings = v),
      (s) => s?.allowRemoteSettings,
      allowRemoteSettings,
      value,
      "settings.confirmationFailed",
    );
  }

  /** syncSentry tells the shell of the app whether it may report its errors. */
  async function syncSentry(enabled: boolean): Promise<void> {
    try {
      await setSentryEnabled(enabled);
    } catch {
      // A shell that cannot take the setting keeps its own default.
    }
  }

  /** setSentryReporting stores the consent and passes it to the shell. */
  function setSentryReporting(value: boolean): Promise<void> {
    return updateToggleSetting(
      { sentryEnabled: value },
      (v) => (sentryEnabled = v),
      (s) => s?.sentryEnabled,
      sentryEnabled,
      value,
      "settings.diagnosticsFailed",
      syncSentry,
    );
  }

  /** setStripTracking stores whether the links in the clipboard lose their tracking parameters. */
  function setStripTracking(value: boolean): Promise<void> {
    return updateToggleSetting(
      { stripTracking: value },
      (v) => (stripTracking = v),
      (s) => s?.stripTracking,
      stripTracking,
      value,
      "settings.stripTrackingFailed",
    );
  }

  /** setBluetooth stores the switch of the Bluetooth path. The core keeps the
   * value even when the radio cannot follow it, so the state of the radio is
   * reported next to the switch. */
  function setBluetooth(value: boolean): Promise<void> {
    return updateToggleSetting(
      { bluetoothEnabled: value },
      (v) => (bluetoothEnabled = v),
      (s) => s?.bluetoothEnabled,
      bluetoothEnabled,
      value,
      "settings.bluetoothFailed",
      () => daemon.refresh(),
    );
  }

  /** setBluetoothPreferText stores whether text may leave the relay for
   * Bluetooth. */
  function setBluetoothPreferText(value: boolean): Promise<void> {
    return updateToggleSetting(
      { bluetoothPreferText: value },
      (v) => (bluetoothPreferText = v),
      (s) => s?.bluetoothPreferText,
      bluetoothPreferText,
      value,
      "settings.bluetoothFailed",
      () => daemon.refresh(),
    );
  }

  /** Longest inactivity threshold the daemon accepts, in days. */
  const maxInactivityThresholdDays = 106751n;

  /** parseInactivityThreshold accepts positive whole days within the daemon limit. */
  function parseInactivityThreshold(value: string): bigint | null {
    const text = value.trim();
    if (!/^\d+$/.test(text)) {
      return null;
    }
    const days = BigInt(text);
    if (days <= 0n || days > maxInactivityThresholdDays) {
      return null;
    }
    return days;
  }

  /** saveInactivityThreshold stores the days after which a returning Personal device is restricted. */
  async function saveInactivityThreshold(): Promise<void> {
    const days = parseInactivityThreshold(inactivityThresholdDraft);
    if (days === null) {
      notice = { kind: "error", text: t("settings.badInactivityThreshold") };
      inactivityThresholdDraft = String(inactivityThreshold);
      return;
    }
    busy = true;
    notice = null;
    try {
      const response = await client.updateSettings({ inactivityThresholdDays: days });
      inactivityThreshold = response.settings?.inactivityThresholdDays ?? days;
      inactivityThresholdDraft = String(inactivityThreshold);
      notice = { kind: "info", text: t("settings.inactivityThresholdSaved") };
    } catch (error) {
      notice = {
        kind: "error",
        text: errorText(error, t("settings.inactivityThresholdFailed")),
      };
      inactivityThresholdDraft = String(inactivityThreshold);
    } finally {
      busy = false;
    }
  }

  /** Stores the folder of the received files; an empty path means the default one. */
  async function saveDownloadsDir(path: string): Promise<void> {
    busy = true;
    notice = null;
    try {
      const response = await client.updateSettings({ downloadsDir: path });
      downloadsDir = response.settings?.downloadsDir ?? path;
      history.downloadsDir = downloadsDir;
      dashboard.downloadsDir = downloadsDir;
      notice = { kind: "info", text: t("settings.folderSaved") };
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.folderFailed")) };
    } finally {
      busy = false;
    }
  }

  async function chooseDownloadsDir(): Promise<void> {
    let path: string | null;
    try {
      path = await pickFolder();
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.dialogFailed")) };
      return;
    }
    if (!path) {
      return;
    }
    await saveDownloadsDir(path);
  }

  async function setPause(choice: PauseChoice): Promise<void> {
    await daemon.setPause(choice);
    if (daemon.error) {
      notice = { kind: "error", text: daemon.error };
    }
  }

  async function savePolicy(next: PolicyTable): Promise<void> {
    const previous = policy;
    policy = next;
    busy = true;
    notice = null;
    try {
      const response = await client.updateSettings(policyRequest(next));
      policy = policyFromSettings(response.settings) ?? next;
    } catch (error) {
      policy = previous;
      notice = {
        kind: "error",
        text: errorText(error, t("settings.policyFailed")),
      };
    } finally {
      busy = false;
    }
  }

  function setCell(condition: PolicyCondition, kind: PolicyKind, patch: Partial<PolicyCell>): void {
    if (!policy) {
      return;
    }
    const cell = policy[condition][kind];
    void savePolicy(withCell(policy, condition, kind, { ...cell, ...patch }));
  }

  function setSize(condition: PolicyCondition, kind: PolicyKind, megabytes: number): void {
    setCell(condition, kind, { maxSizeBytes: bytesOf(megabytes) });
  }

  function setRelay(condition: PolicyCondition, relay: boolean): void {
    if (!policy) {
      return;
    }
    void savePolicy(withRelay(policy, condition, relay));
  }

  function setRelayLimit(megabytes: number): void {
    if (!policy) {
      return;
    }
    void savePolicy({ ...policy, relayMaxSizeBytes: bytesOf(megabytes) });
  }

  async function resetPolicy(): Promise<void> {
    busy = true;
    notice = null;
    try {
      const response = await client.updateSettings({ resetPolicy: true });
      policy = policyFromSettings(response.settings);
      notice = { kind: "info", text: t("settings.policyReset") };
    } catch (error) {
      notice = {
        kind: "error",
        text: errorText(error, t("settings.policyResetFailed")),
      };
    } finally {
      busy = false;
    }
  }

  /** setUpdateInterval changes the interval of the background checks. */
  function setUpdateInterval(event: Event): void {
    if (!(event.currentTarget instanceof HTMLSelectElement)) {
      return;
    }
    const value = event.currentTarget.value;
    if (isCheckInterval(value)) {
      void updater.setInterval(value);
    }
  }

  /** Shows the lifetimes and fills the fields with them. */
  function showTTL(next: HistoryTTL | null): void {
    ttl = next;
    if (next) {
      ttlDrafts = {
        text: lifetimeText(next.text),
        image: lifetimeText(next.image),
        files: lifetimeText(next.files),
      };
    }
  }

  async function saveTTL(kind: TTLKind): Promise<void> {
    const seconds = parseLifetime(ttlDrafts[kind]);
    if (seconds === null) {
      notice = { kind: "error", text: t("settings.badLifetime") };
      showTTL(ttl);
      return;
    }
    busy = true;
    notice = null;
    try {
      const response = await client.updateSettings(ttlRequest(kind, seconds));
      showTTL(ttlFromSettings(response.settings));
      notice = { kind: "info", text: t("settings.lifetimeSaved") };
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.lifetimeFailed")) };
      showTTL(ttl);
    } finally {
      busy = false;
    }
  }

  async function resetTTL(): Promise<void> {
    busy = true;
    notice = null;
    try {
      const response = await client.updateSettings({ resetHistoryTtl: true });
      showTTL(ttlFromSettings(response.settings));
      notice = { kind: "info", text: t("settings.lifetimesReset") };
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.lifetimesResetFailed")) };
    } finally {
      busy = false;
    }
  }

  async function setFriends(on: boolean): Promise<void> {
    busy = true;
    notice = null;
    try {
      await client.setFriendsDiscovery({ on });
      await daemon.refresh();
    } catch (error) {
      notice = {
        kind: "error",
        text: errorText(error, t("settings.friendsFailed")),
      };
    } finally {
      busy = false;
    }
  }

  async function setLogin(enabled: boolean): Promise<void> {
    busy = true;
    notice = null;
    try {
      login = await setLoginItem(enabled);
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.loginFailed")) };
    } finally {
      busy = false;
    }
  }

  /** exportSettingsFile keeps the settings in a file the user picks. */
  async function exportSettingsFile(): Promise<void> {
    busy = true;
    notice = null;
    try {
      const response = await client.exportSettings({
        appSettings: appSectionOf(theme.mode, loginEnabled, {
          enabled: updater.config.enabled,
          betaChannel: updater.config.betaChannel,
          interval: updater.config.interval,
        }),
      });
      const target = await pickSettingsTarget(response.fileName);
      if (!target) {
        return;
      }
      await writeSettingsFile(target, new TextDecoder().decode(response.document));
      notice = { kind: "info", text: t("settings.exportSaved", { path: target }) };
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.exportFailed")) };
    } finally {
      busy = false;
    }
  }

  /** importSettingsFile applies the settings of a file the user picks. Keys the
   * file does not carry keep their values. */
  async function importSettingsFile(): Promise<void> {
    busy = true;
    notice = null;
    const notes: string[] = [];
    try {
      const source = await pickSettingsSource();
      if (!source) {
        return;
      }
      const text = await readSettingsFile(source);
      const response = await client.importSettings({
        document: new TextEncoder().encode(text),
      });

      const app = desktopSectionOf(text);
      if (app.theme) {
        theme.set(app.theme);
      }
      if (app.loginItem !== undefined) {
        try {
          login = await setLoginItem(app.loginItem);
        } catch {
          notes.push(t("settings.importLoginSkipped"));
        }
      }
      if (app.updates) {
        await updater.setConfig(app.updates);
      }
      if (!(await load())) {
        return;
      }

      if (response.fromNewerVersion) {
        notes.unshift(t("settings.importNewer"));
      }
      if (response.ignored.length > 0) {
        notes.push(t("settings.importIgnored", { keys: response.ignored.join(", ") }));
      }
      notice = {
        kind: "info",
        text:
          notes.length > 0
            ? `${t("settings.imported")} ${notes.join(" ")}`
            : t("settings.imported"),
      };
    } catch (error) {
      notice = { kind: "error", text: errorText(error, t("settings.importFailed")) };
    } finally {
      busy = false;
    }
  }

  function changeTheme(event: Event): void {
    if (!(event.currentTarget instanceof HTMLSelectElement)) {
      return;
    }
    const value = event.currentTarget.value;
    if (value === "system" || value === "light" || value === "dark") {
      theme.set(value);
    }
  }

  function changeDashboardLimit(event: Event): void {
    if (!(event.currentTarget instanceof HTMLSelectElement)) {
      return;
    }
    const value = Number(event.currentTarget.value);
    if (isDashboardLimit(value)) {
      dashboard.setLimit(value);
    }
  }

  function selectTab(id: TabID): void {
    activeTab = id;
  }
</script>

{#snippet appearance()}
  <section class="section">
    <h3 class="section-title">{t("settings.appearance")}</h3>
    <div class="list">
      <label class="form-row">
        <span class="label">{t("settings.theme")}</span>
        <select aria-label={t("settings.theme")} value={theme.mode} onchange={changeTheme}>
          <option value="system">{t("settings.themeAuto")}</option>
          <option value="light">{t("settings.themeLight")}</option>
          <option value="dark">{t("settings.themeDark")}</option>
        </select>
      </label>
    </div>
  </section>
{/snippet}

{#snippet dashboardSection()}
  <section class="section">
    <h3 class="section-title">{t("settings.dashboard")}</h3>
    <div class="list">
      <label class="form-row">
        <span class="label">
          {t("settings.dashboardItems")}
          <small>{t("settings.dashboardItemsHint")}</small>
        </span>
        <select
          aria-label={t("settings.dashboardItems")}
          value={dashboard.limit}
          onchange={changeDashboardLimit}
        >
          {#each DASHBOARD_LIMIT_OPTIONS as option (option)}
            <option value={option}>{option}</option>
          {/each}
        </select>
      </label>
    </div>
  </section>
{/snippet}

{#snippet startup()}
  <section class="section">
    <h3 class="section-title">{t("settings.startup")}</h3>
    <div class="list">
      <label class="toggle form-row">
        <input
          type="checkbox"
          checked={loginEnabled}
          disabled={busy || login === null || login.status === "unsupported"}
          onchange={(event) => void setLogin(event.currentTarget.checked)}
        />
        <span>
          {t("settings.startAtLogin")}
          <small>{t(loginHint)}</small>
        </span>
      </label>
    </div>
  </section>
{/snippet}

{#snippet updates()}
  <section class="section">
    <h3 class="section-title">{t("settings.updates")}</h3>
    <div class="list">
      <label class="toggle form-row">
        <input
          type="checkbox"
          checked={updater.config.enabled}
          disabled={updater.busy}
          onchange={(event) => void updater.setEnabled(event.currentTarget.checked)}
        />
        <span>
          {t("settings.updatesAuto")}
          <small>{t("settings.updatesAutoHint")}</small>
        </span>
      </label>
      <label class="form-row">
        <span class="label">{t("settings.updatesInterval")}</span>
        <select
          aria-label={t("settings.updatesInterval")}
          value={updater.config.interval}
          disabled={!updater.config.enabled || updater.busy}
          onchange={setUpdateInterval}
        >
          {#each updateIntervals as option (option.value)}
            <option value={option.value}>{t(option.labelKey)}</option>
          {/each}
        </select>
      </label>
      <label class="toggle form-row">
        <input
          type="checkbox"
          checked={updater.config.betaChannel}
          disabled={updater.busy}
          onchange={(event) => void updater.setBetaChannel(event.currentTarget.checked)}
        />
        <span>
          {t("settings.updatesBeta")}
          <small>{t("settings.updatesBetaHint")}</small>
        </span>
      </label>
    </div>
    <div class="list">
      <div class="form-row">
        <span class="label">
          {t("settings.updatesVersion", {
            version: updater.currentVersion || t("updates.unknownVersion"),
          })}
          <small>{t("settings.updatesLastChecked", { time: updateLastChecked })}</small>
          {#if updateState}
            <small>{updateState}</small>
          {/if}
        </span>
        <div class="toolbar">
          <button
            class="button"
            type="button"
            disabled={updater.busy}
            onclick={() => void updater.checkNow()}
          >
            {#if updater.status.kind === "checking"}
              <Spinner size={14} />
            {:else}
              {t("settings.updatesCheckNow")}
            {/if}
          </button>
          {#if updater.hasUpdate}
            <button class="button" type="button" onclick={() => updater.openDialog()}>
              {t("settings.updatesView")}
            </button>
          {/if}
        </div>
      </div>
    </div>
  </section>
{/snippet}

{#snippet applicationLog()}
  <section class="section">
    <div class="list">
      <button class="nav-row" type="button" onclick={() => (page = "journal")}>
        <span class="label">
          {t("settings.applicationLog")}
          <small>{t("settings.applicationLogHint")}</small>
        </span>
        <Icon name="chevronRight" size={14} stroke={1.6} />
      </button>
    </div>
  </section>
{/snippet}

{#snippet settingsFile()}
  <section class="section">
    <h3 class="section-title">{t("settings.settingsFile")}</h3>
    <div class="list">
      <div class="form-row">
        <span class="label">{t("settings.settingsFileHint")}</span>
        <div class="toolbar">
          <button
            class="button"
            type="button"
            onclick={() => void exportSettingsFile()}
            disabled={busy}
          >
            {t("settings.exportSettings")}
          </button>
          <button
            class="button"
            type="button"
            onclick={() => void importSettingsFile()}
            disabled={busy}
          >
            {t("settings.importSettings")}
          </button>
        </div>
      </div>
    </div>
  </section>
{/snippet}

<div class="settings">
  {#if page === "journal"}
    <JournalSettings onback={() => (page = "index")} />
  {:else}
    <Tabs
      items={tabItems}
      active={activeTab}
      ariaLabel={t("settings.tabsAria")}
      idPrefix="settings"
      onSelect={selectTab}
    />

    <Notice {notice} />

    {#if !daemon.connected}
      <DaemonState message={t("settings.daemonNotRunning")} />
    {/if}

    <div
      id="settings-panel"
      class="panel"
      role="tabpanel"
      aria-labelledby="settings-tab-{activeTab}"
      tabindex="0"
    >
      {#if activeTab === "general"}
        {#if daemon.connected}
          <section class="section">
            <h3 class="section-title">
              <span class="grow">{t(deviceNameKey())}</span>
              <span class="mono count">{shortDeviceID(daemon.deviceID)}</span>
            </h3>
            <div class="list">
              <div class="form-row">
                <label class="label" for="device-name">{t("settings.deviceName")}</label>
                <input
                  id="device-name"
                  class="name-input"
                  type="text"
                  bind:value={name}
                  maxlength="128"
                  disabled={busy || !loaded}
                  onkeydown={(event) => {
                    if (event.key === "Enter") void saveName();
                  }}
                />
                <button
                  class="button"
                  type="button"
                  onclick={() => void saveName()}
                  disabled={busy || !loaded}
                >
                  {t("common.save")}
                </button>
              </div>
            </div>
            <p class="section-footer">{t("settings.nameFooter")}</p>
          </section>
        {/if}

        {@render appearance()}

        {@render dashboardSection()}

        {@render startup()}

        {@render updates()}

        {@render applicationLog()}

        {@render settingsFile()}
      {:else if activeTab === "clipboard"}
        {#if daemon.connected}
          <section class="section">
            <h3 class="section-title">{t("common.clipboard")}</h3>
            {#if daemon.manualClipboard}
              <p class="notice warn">
                {t("settings.clipboardManual")}
                {#if daemon.clipboardNote}
                  <span class="note">{daemon.clipboardNote}</span>
                {/if}
              </p>
            {/if}
            <div class="list">
              <div class="form-row">
                <span class="label">{daemon.pauseText}</span>
                <div class="toolbar">
                  {#each pauses as option (option.choice)}
                    <button
                      class="button small"
                      class:primary={option.choice === "off" && daemon.paused}
                      type="button"
                      onclick={() => void setPause(option.choice)}
                    >
                      {t(option.labelKey)}
                    </button>
                  {/each}
                </div>
              </div>
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  checked={!requireConfirmation}
                  disabled={busy || !loaded}
                  onchange={(event) =>
                    void setConfirmation("clipboard", !event.currentTarget.checked)}
                />
                <span>
                  {t("settings.allowClipboard")}
                  <small>{t("settings.allowClipboardHint")}</small>
                </span>
              </label>
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  checked={stripTracking}
                  disabled={busy || !loaded}
                  onchange={(event) => void setStripTracking(event.currentTarget.checked)}
                />
                <span>
                  {t("settings.stripTracking")}
                  <small>{t("settings.stripTrackingHint")}</small>
                </span>
              </label>
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  checked={privacy.maskSensitive}
                  onchange={(event) => privacy.setMaskSensitive(event.currentTarget.checked)}
                />
                <span>
                  {t("settings.maskSensitive")}
                  <small>{t("settings.maskSensitiveHint")}</small>
                </span>
              </label>
            </div>
            {#if daemon.manualClipboard}
              <p class="section-footer">{t("settings.clipboardManualHint")}</p>
            {/if}
          </section>

          {#if ttl}
            <section class="section">
              <h3 class="section-title">
                <span class="grow">{t("nav.history")}</span>
                <button
                  class="button small"
                  type="button"
                  onclick={() => void resetTTL()}
                  disabled={busy}
                >
                  {t("settings.resetLifetimes")}
                </button>
              </h3>
              <div class="list">
                {#each ttlKinds as kind (kind.key)}
                  <label class="form-row">
                    <span class="label">{t(kind.label)}</span>
                    <input
                      class="short"
                      type="text"
                      value={ttlDrafts[kind.key]}
                      aria-label={t("settings.lifetimeAria", { kind: t(kind.label) })}
                      disabled={busy}
                      onchange={(event) => {
                        ttlDrafts = { ...ttlDrafts, [kind.key]: event.currentTarget.value };
                        void saveTTL(kind.key);
                      }}
                    />
                  </label>
                {/each}
              </div>
              <p class="section-footer">{t("settings.lifetimeFooter")}</p>
            </section>
          {/if}
        {/if}
      {:else if activeTab === "files"}
        {#if daemon.connected}
          <section class="section">
            <h3 class="section-title">{t("settings.receivedFiles")}</h3>
            <div class="list">
              <div class="form-row">
                <span class="label">
                  {t("settings.saveTo")}
                  <span class="mono path hint">{downloadsDir}</span>
                </span>
                <button
                  class="button"
                  type="button"
                  onclick={() => void saveDownloadsDir("")}
                  disabled={busy || !loaded}
                >
                  {t("settings.useDefaultFolder")}
                </button>
                <button
                  class="button"
                  type="button"
                  onclick={() => void chooseDownloadsDir()}
                  disabled={busy || !loaded}
                >
                  {t("settings.chooseFolder")}
                </button>
              </div>
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  checked={!requireFileConfirmation}
                  disabled={busy || !loaded}
                  onchange={(event) => void setConfirmation("files", !event.currentTarget.checked)}
                />
                <span>
                  {t("settings.allowFiles")}
                  <small>{t("settings.allowFilesHint")}</small>
                </span>
              </label>
            </div>
            <p class="section-footer">{t("settings.receivedFooter")}</p>
          </section>

          {#if policy}
            {@const table = policy}
            <section class="section">
              <h3 class="section-title">
                <span class="grow">{t("settings.networkPolicy")}</span>
                <button
                  class="button small"
                  type="button"
                  onclick={() => void resetPolicy()}
                  disabled={busy}
                >
                  {t("settings.resetDefaults")}
                </button>
              </h3>
              {#each conditions as condition (condition.key)}
                {@const conditionLabel = t(condition.label)}
                <div class="list">
                  <label class="toggle form-row">
                    <input
                      type="checkbox"
                      aria-label={t("settings.conditionRelayAria", { condition: conditionLabel })}
                      checked={table[condition.key].relay}
                      disabled={busy}
                      onchange={(event) => setRelay(condition.key, event.currentTarget.checked)}
                    />
                    <span class="relay-label">{t("settings.relay")}</span>
                    <span>
                      <strong>{conditionLabel}</strong>
                      <small>{t(condition.hint)}</small>
                    </span>
                  </label>
                  {#each kinds as kind (kind.key)}
                    {@const cell = table[condition.key][kind.key]}
                    <div class="form-row">
                      <span class="label">{t(kind.label)}</span>
                      <select
                        value={cell.action}
                        aria-label={t("settings.kindActionAria", {
                          condition: conditionLabel,
                          kind: t(kind.label),
                        })}
                        disabled={busy}
                        onchange={(event) =>
                          setCell(condition.key, kind.key, {
                            action: Number(event.currentTarget.value),
                          })}
                      >
                        {#each actions as action (action.value)}
                          <option value={action.value}>{t(action.label)}</option>
                        {/each}
                      </select>
                      <input
                        class="short"
                        type="number"
                        min="1"
                        max="102400"
                        step="1"
                        aria-label={t("settings.kindLimitAria", {
                          condition: conditionLabel,
                          kind: t(kind.label),
                        })}
                        value={megabytesOf(cell.maxSizeBytes)}
                        disabled={busy || cell.action !== PolicyAction.AUTO}
                        onchange={(event) =>
                          setSize(condition.key, kind.key, event.currentTarget.valueAsNumber)}
                      />
                      <span class="muted">MiB</span>
                    </div>
                  {/each}
                </div>
              {/each}
              <div class="list">
                <label class="form-row">
                  <span class="label">
                    {t("settings.relayLimit")}
                    <small>{t("settings.relayLimitHint")}</small>
                  </span>
                  <input
                    class="short"
                    type="number"
                    min="1"
                    max="102400"
                    step="1"
                    aria-label={t("settings.relayLimitAria")}
                    value={megabytesOf(table.relayMaxSizeBytes)}
                    disabled={busy}
                    onchange={(event) => setRelayLimit(event.currentTarget.valueAsNumber)}
                  />
                  <span class="muted">MiB</span>
                </label>
              </div>
              <p class="section-footer">{t("settings.policyFooter")}</p>
            </section>
          {/if}
        {/if}
      {:else if activeTab === "network"}
        {#if daemon.connected}
          <section class="section">
            <h3 class="section-title">{t("devices.friends")}</h3>
            <div class="list">
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  checked={friendsOn}
                  disabled={busy || !daemon.connected}
                  onchange={(event) => void setFriends(event.currentTarget.checked)}
                />
                <span>
                  {t("settings.findFriends")}
                  <small>
                    {#if friendsOn}
                      {t("settings.searchingFor", { time: friendsLeft })}
                    {:else}
                      {t("settings.searchingOff")}
                    {/if}
                  </small>
                </span>
              </label>
            </div>
          </section>

          <section class="section">
            <h3 class="section-title">{t("settings.pairedDevices")}</h3>
            <div class="list">
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  aria-label={t("settings.allowRemote")}
                  checked={allowRemoteSettings}
                  disabled={busy || !loaded}
                  onchange={(event) => void setRemoteSettings(event.currentTarget.checked)}
                />
                <span>
                  {t("settings.allowRemote")}
                  <small>{t("settings.allowRemoteHint")}</small>
                </span>
              </label>
              <div class="form-row">
                <label class="label" for="inactivity-threshold">
                  {t("settings.inactivityThreshold")}
                  <small>{t("settings.inactivityThresholdHint")}</small>
                </label>
                <input
                  id="inactivity-threshold"
                  class="short"
                  type="number"
                  min="1"
                  max="106751"
                  step="1"
                  aria-label={t("settings.inactivityThresholdAria")}
                  value={inactivityThresholdDraft}
                  disabled={busy || !loaded}
                  oninput={(event) => (inactivityThresholdDraft = event.currentTarget.value)}
                  onkeydown={(event) => {
                    if (event.key === "Enter") void saveInactivityThreshold();
                  }}
                />
                <span class="muted">{t("settings.inactivityThresholdUnit")}</span>
                <button
                  class="button"
                  type="button"
                  aria-label={t("settings.saveInactivityThreshold")}
                  onclick={() => void saveInactivityThreshold()}
                  disabled={busy || !loaded}
                >
                  {t("common.save")}
                </button>
              </div>
            </div>
          </section>

          <section class="section">
            <h3 class="section-title">{t("settings.bluetooth")}</h3>
            <div class="list">
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  checked={bluetoothEnabled}
                  disabled={busy || !loaded || (!bluetooth.supported && !bluetoothEnabled)}
                  onchange={(event) => void setBluetooth(event.currentTarget.checked)}
                />
                <span>
                  {t("settings.bluetoothEnable")}
                  {#if bluetooth.blocked}
                    <small>{t(bluetooth.state)}</small>
                  {:else}
                    <small>{t(bluetooth.state)} - {t(bluetooth.hint)}</small>
                  {/if}
                </span>
              </label>
              <label class="toggle form-row">
                <input
                  type="checkbox"
                  checked={bluetoothPreferText}
                  disabled={busy || !loaded || !bluetooth.supported}
                  onchange={(event) => void setBluetoothPreferText(event.currentTarget.checked)}
                />
                <span>
                  {t("settings.bluetoothPreferText")}
                  <small>{t("settings.bluetoothPreferTextHint")}</small>
                </span>
              </label>
            </div>
            {#if bluetooth.blocked}
              <p class="notice warn">
                {t(bluetooth.hint)}
                {#if bluetooth.detail}
                  <span class="note">{bluetooth.detail}</span>
                {/if}
              </p>
            {/if}
            <p class="section-footer">{t("settings.bluetoothTextOnly")}</p>
          </section>

          <RelaySection />
        {/if}
      {:else if daemon.connected}
        <section class="section">
          <h3 class="section-title">{t("settings.diagnosticsSection")}</h3>
          {#if daemon.keystoreInFile}
            <p class="notice warn">{t("settings.keystoreFile")}</p>
          {/if}
          <div class="list">
            <label class="toggle form-row">
              <input
                type="checkbox"
                checked={sentryEnabled}
                disabled={busy || !loaded}
                onchange={(event) => void setSentryReporting(event.currentTarget.checked)}
              />
              <span>
                {t("settings.diagnostics")}
                <small>{t("settings.diagnosticsHint")}</small>
              </span>
            </label>
          </div>
        </section>
      {/if}
    </div>
  {/if}
</div>

<style>
  .settings {
    display: flex;
    flex-direction: column;
    gap: 16px;
    width: 100%;
    max-width: 680px;
    margin: 0 auto;
  }

  .panel {
    display: flex;
    flex-direction: column;
    gap: 22px;
  }

  .name-input {
    width: 220px;
  }

  .path {
    overflow-wrap: anywhere;
  }

  .note {
    display: block;
    margin-top: 2px;
    font-size: 11px;
    color: var(--secondary);
  }

  .short {
    width: 80px;
  }

  .relay-label {
    font-size: 12px;
    color: var(--muted);
  }

  .nav-row {
    display: flex;
    align-items: center;
    gap: 12px;
    width: 100%;
    min-height: 40px;
    padding: 10px 12px;
    border: 0;
    border-radius: 0;
    color: var(--text);
    background: transparent;
    font: inherit;
    text-align: left;
  }

  .nav-row:hover {
    background-color: var(--hover);
  }

  .nav-row :global(.icon) {
    flex: none;
    color: var(--muted);
  }
</style>
