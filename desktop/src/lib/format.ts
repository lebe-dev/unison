import {
  Kind,
  Path,
  Platform,
  Role,
  TransferDirection,
  TransferState,
  type ClipItem,
  type Device,
  type Representation,
  type Transfer,
} from "./api/gen/unison/local/v1/local_pb";
import { getLocale, translate, type MessageKey } from "./i18n";

const ROLE_LABELS: Partial<Record<number, MessageKey>> = {
  [Role.PERSONAL]: "format.role.personal",
  [Role.FRIENDS]: "format.role.friends",
};

const PLATFORM_LABELS: Partial<Record<number, string>> = {
  [Platform.MACOS]: "macOS",
  [Platform.WINDOWS]: "Windows",
  [Platform.ANDROID]: "Android",
  [Platform.LINUX]: "Linux",
};

const PATH_LABELS: Partial<Record<number, MessageKey>> = {
  [Path.LAN]: "format.path.lan",
  [Path.RELAY]: "format.path.relay",
  [Path.BLUETOOTH]: "format.path.bluetooth",
};

/** roleLabel returns the name of a device role. */
export function roleLabel(role: Role): string {
  return translate(ROLE_LABELS[role] ?? "format.role.unknown");
}

/** platformLabel returns the name of the operating system of a device. */
export function platformLabel(platform: Platform): string {
  return PLATFORM_LABELS[platform] ?? translate("format.platform.unknown");
}

/** pathLabel returns the connection path to a device, or an empty string when
 * the device is offline. */
export function pathLabel(path: Path): string {
  const key = PATH_LABELS[path];
  return key ? translate(key) : "";
}

/** peerPathLabel returns the current path to a paired device, or an empty
 * string when the device is offline or not known. */
export function peerPathLabel(
  devices: readonly Pick<Device, "deviceId" | "online" | "path">[],
  deviceId: string,
): string {
  const device = devices.find((candidate) => candidate.deviceId === deviceId && candidate.online);
  return device ? pathLabel(device.path) : "";
}

/** shortDeviceID groups the first characters of a device ID for reading. */
export function shortDeviceID(deviceID: string): string {
  const head = deviceID.slice(0, 12).toUpperCase();
  return head.replace(/(.{4})(?=.)/g, "$1 ");
}

/** deviceLabel returns a device's name or its short ID when unnamed. */
export function deviceLabel(device: Pick<Device, "deviceId" | "name">): string {
  return device.name || shortDeviceID(device.deviceId);
}

/** originLabel resolves an item's origin device ID to a display name. */
export function originLabel(
  origin: string,
  selfDeviceID: string,
  devices: readonly Pick<Device, "deviceId" | "name">[],
): string {
  if (!origin) {
    return "";
  }
  if (selfDeviceID && origin === selfDeviceID) {
    return translate("common.thisDevice");
  }
  const device = devices.find((candidate) => candidate.deviceId === origin);
  return device?.name || shortDeviceID(origin);
}

/** formatTime renders a unix millisecond timestamp as the local time of day. */
export function formatTime(value: bigint | number): string {
  const ms = typeof value === "bigint" ? Number(value) : value;
  if (!ms) {
    return "";
  }
  return new Date(ms).toLocaleTimeString(getLocale(), {
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** formatDateTime renders a unix millisecond timestamp as a local date and
 * time. */
export function formatDateTime(value: bigint | number): string {
  const ms = typeof value === "bigint" ? Number(value) : value;
  if (!ms) {
    return "";
  }
  return new Date(ms).toLocaleString(getLocale(), {
    dateStyle: "medium",
    timeStyle: "short",
  });
}

const KIND_LABELS: Partial<Record<number, MessageKey>> = {
  [Kind.TEXT]: "format.kind.text",
  [Kind.IMAGE]: "format.kind.image",
  [Kind.FILES]: "format.kind.files",
};

const TRANSFER_STATE_LABELS: Partial<Record<number, MessageKey>> = {
  [TransferState.PENDING]: "format.transferState.pending",
  [TransferState.OFFERED]: "format.transferState.offered",
  [TransferState.TRANSFERRING]: "format.transferState.transferring",
  [TransferState.DONE]: "format.transferState.done",
  [TransferState.DECLINED]: "format.transferState.declined",
  [TransferState.CANCELED]: "format.transferState.canceled",
  [TransferState.FAILED]: "format.transferState.failed",
};

const TRANSFER_DIRECTION_LABELS: Partial<Record<number, MessageKey>> = {
  [TransferDirection.OUTGOING]: "format.transferDirection.sent",
  [TransferDirection.INCOMING]: "format.transferDirection.received",
};

/** kindLabel returns the name of a clip kind. */
export function kindLabel(kind: Kind): string {
  return translate(KIND_LABELS[kind] ?? "format.kind.item");
}

/** transferStateLabel returns the name of a transfer state. */
export function transferStateLabel(state: TransferState): string {
  return translate(TRANSFER_STATE_LABELS[state] ?? "format.transferState.unknown");
}

/** transferDirectionLabel returns the direction of a transfer from the point
 * of view of this device. */
export function transferDirectionLabel(direction: TransferDirection): string {
  const key = TRANSFER_DIRECTION_LABELS[direction];
  return key ? translate(key) : "";
}

const SIZE_UNITS = ["B", "KB", "MB", "GB", "TB"];

/** formatBytes renders a byte count with a unit. */
export function formatBytes(value: bigint | number): string {
  const bytes = typeof value === "bigint" ? Number(value) : value;
  if (!Number.isFinite(bytes) || bytes < 0) {
    return "";
  }
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  let size = bytes;
  let unit = 0;
  while (size >= 1024 && unit < SIZE_UNITS.length - 1) {
    size /= 1024;
    unit += 1;
  }
  const digits = size >= 100 ? 0 : 1;
  return `${size.toFixed(digits)} ${SIZE_UNITS[unit]}`;
}

/** filesCountText names a number of files, with the plural of the locale. */
export function filesCountText(count: number): string {
  return translate("format.filesCount", { count });
}

/** itemSize returns the total size of the payloads of a clip item. */
export function itemSize(item: ClipItem | undefined): number {
  if (!item) {
    return 0;
  }
  return item.representations.reduce((total, rep) => total + Number(rep.size), 0);
}

/** representation returns the first payload of the item with the given MIME
 * prefix. */
function representation(item: ClipItem, prefix: string): Representation | undefined {
  return item.representations.find((rep) => rep.mimeType.startsWith(prefix));
}

/** decodeText decodes the payload of a text representation. */
function decodeText(rep: Representation | undefined): string {
  if (!rep || rep.inlineBytes.length === 0) {
    return "";
  }
  return new TextDecoder().decode(rep.inlineBytes);
}

/** textSnippet returns the inline text of an item on a single line, with an
 * optional change applied before it is shortened. */
export function textSnippet(
  item: ClipItem | undefined,
  limit = 80,
  transform?: (text: string) => string,
): string {
  const text = textContent(item);
  return snippetText(transform ? transform(text) : text, limit);
}

/** snippetText returns text on a single line, shortened to the limit. */
export function snippetText(text: string, limit = 80): string {
  const line = text.replace(/\s+/g, " ").trim();
  if (line.length <= limit) {
    return line;
  }
  return `${line.slice(0, limit - 1).trimEnd()}...`;
}

/** textContent returns the inline text of an item, with the HTML flavour as a
 * fallback. */
export function textContent(item: ClipItem | undefined): string {
  if (!item) {
    return "";
  }
  return (
    decodeText(representation(item, "text/plain")) || decodeText(representation(item, "text/html"))
  );
}

/** historyTitle returns a short title of a history entry. It never contains
 * more than a few words of a text item. An optional change is applied to the
 * text before it is shortened. */
export function historyTitle(
  item: ClipItem | undefined,
  transform?: (text: string) => string,
): string {
  if (!item) {
    return "";
  }
  switch (item.kind) {
    case Kind.TEXT: {
      const snippet = textSnippet(item, 60, transform);
      return snippet || translate("format.textItem");
    }
    case Kind.IMAGE:
      return translate("format.imageTitle", { size: formatBytes(itemSize(item)) });
    case Kind.FILES: {
      const names = item.representations.map((rep) => rep.fileName).filter((name) => name !== "");
      if (names.length === 0) {
        return translate("format.kind.files");
      }
      if (names.length === 1) {
        return names[0];
      }
      return translate("format.filesAndMore", {
        name: names[0],
        count: names.length - 1,
      });
    }
    default:
      return translate("format.kind.item");
  }
}

/** fileNames returns the file names of a history entry. */
export function fileNames(item: ClipItem | undefined): string[] {
  if (!item) {
    return [];
  }
  return item.representations.map((rep) => rep.fileName).filter((name) => name !== "");
}

/** Visual category of a file, used for its icon tint. */
export type FileCategory = "image" | "document" | "archive" | "media" | "code" | "other";

const IMAGE_EXTENSIONS = new Set([
  "jpg",
  "jpeg",
  "png",
  "gif",
  "webp",
  "heic",
  "heif",
  "svg",
  "bmp",
  "tif",
  "tiff",
  "avif",
  "ico",
]);

const DOCUMENT_EXTENSIONS = new Set([
  "pdf",
  "doc",
  "docx",
  "xls",
  "xlsx",
  "ppt",
  "pptx",
  "txt",
  "md",
  "rtf",
  "csv",
  "pages",
  "numbers",
  "key",
  "odt",
  "ods",
]);

const ARCHIVE_EXTENSIONS = new Set([
  "zip",
  "tar",
  "gz",
  "tgz",
  "bz2",
  "xz",
  "7z",
  "rar",
  "dmg",
  "pkg",
  "deb",
  "rpm",
  "msi",
  "exe",
  "apk",
  "iso",
]);

const MEDIA_EXTENSIONS = new Set([
  "mp4",
  "mov",
  "mkv",
  "webm",
  "avi",
  "m4v",
  "mp3",
  "wav",
  "flac",
  "m4a",
  "ogg",
  "aac",
  "opus",
]);

const CODE_EXTENSIONS = new Set([
  "js",
  "jsx",
  "ts",
  "tsx",
  "py",
  "go",
  "rs",
  "c",
  "cc",
  "cpp",
  "h",
  "java",
  "kt",
  "swift",
  "rb",
  "php",
  "sh",
  "zsh",
  "json",
  "yaml",
  "yml",
  "toml",
  "xml",
  "html",
  "css",
  "scss",
  "sql",
]);

/** fileExtension returns the short uppercase extension of a file name, or an
 * empty string when none is suitable for a badge. */
export function fileExtension(name: string): string {
  const base = name.split(/[\\/]/).pop() ?? "";
  const dot = base.lastIndexOf(".");
  if (dot <= 0 || dot === base.length - 1) {
    return "";
  }
  const ext = base.slice(dot + 1).toUpperCase();
  if (ext.length > 4 || !/^[A-Z0-9]+$/.test(ext)) {
    return "";
  }
  return ext;
}

/** fileCategory classifies a file by its extension or MIME type. */
export function fileCategory(name: string, mimeType = ""): FileCategory {
  const ext = fileExtension(name).toLowerCase();
  if (IMAGE_EXTENSIONS.has(ext) || mimeType.startsWith("image/")) {
    return "image";
  }
  if (DOCUMENT_EXTENSIONS.has(ext) || mimeType === "application/pdf") {
    return "document";
  }
  if (ARCHIVE_EXTENSIONS.has(ext)) {
    return "archive";
  }
  if (MEDIA_EXTENSIONS.has(ext) || mimeType.startsWith("video/") || mimeType.startsWith("audio/")) {
    return "media";
  }
  if (CODE_EXTENSIONS.has(ext)) {
    return "code";
  }
  return "other";
}

/** downloadPercent returns the share of a byte download that is done. */
export function downloadPercent(downloaded: number, total: number): number {
  if (total <= 0) {
    return 0;
  }
  return Math.min(100, Math.max(0, Math.round((downloaded / total) * 100)));
}

/** progressPercent returns the share of the transferred bytes, 0 when the size
 * is unknown. */
export function progressPercent(transfer: Transfer): number {
  return downloadPercent(Number(transfer.bytes), Number(transfer.totalBytes));
}

/** transferFilesText returns a short description of the files of a
 * transfer. */
export function transferFilesText(transfer: Transfer): string {
  if (transfer.files.length === 1) {
    return transfer.files[0].name;
  }
  return filesCountText(transfer.files.length);
}
