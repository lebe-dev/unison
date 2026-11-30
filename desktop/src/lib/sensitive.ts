/** Kind of a value that has to stay hidden until the user asks for it. */
export type SensitiveKind = "token" | "password" | "privateKey" | "credentials";

/** Range of a sensitive value in a text. */
export interface SensitiveSpan {
  start: number;
  end: number;
  kind: SensitiveKind;
}

/** HIDDEN replaces a sensitive value in a shortened text. */
export const HIDDEN = "••••••";

/** A token with a known prefix of a service. */
const TOKEN_PATTERNS: readonly RegExp[] = [
  /\bsk-[A-Za-z0-9_-]{16,}/g,
  /\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}/g,
  /\bgh[pousr]_[A-Za-z0-9]{20,}/g,
  /\bgithub_pat_[A-Za-z0-9_]{20,}/g,
  /\bglpat-[A-Za-z0-9_-]{20,}/g,
  /\bnpm_[A-Za-z0-9]{30,}/g,
  /\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/g,
  /\bxox[abposr]-[A-Za-z0-9-]{10,}/g,
  /\bAIza[0-9A-Za-z_-]{35,}/g,
  /\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/g,
  /\b[0-9]{8,10}:[A-Za-z0-9_-]{35}\b/g,
];

/** Private keys, from the begin marker to the end marker. */
const PRIVATE_KEY =
  /-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----[\s\S]*?-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----/g;

/** Password in the userinfo of a URL. */
const URL_PASSWORD = /\b(?:https?|ftp):\/\/[^\s/:@]+:([^\s/@]+)@/g;

/** Credentials of an Authorization header. */
const AUTHORIZATION = /\b(?:Bearer|Basic)\s+([A-Za-z0-9._~+/=-]{8,})/g;

/** Assignment of a value to a name that usually holds a secret. */
const SECRET_ASSIGNMENT =
  /(?:^|[^A-Za-z0-9])((?:password|passwd|pwd|pass|secret|client[_-]?secret|api[_-]?key|apikey|access[_-]?key|access[_-]?token|auth[_-]?token|refresh[_-]?token|token|private[_-]?key))["']?[ \t]*[:=][ \t]*(<[^>\n]*>|\{\{[^}\n]*\}\}|"[^"\n]*"|'[^'\n]*'|[^\s,;]{4,})/gi;

/** Value that a template or an example uses instead of a secret. */
const PLACEHOLDER = /^(?:\*+|x+|null|true|false|undefined|none|n\/a|<.*>|\{\{.*\}\}|\$\{.*\})$/i;

/** collect adds the matches of a pattern to the spans. A capture group names
 * the value, the whole match is used otherwise. */
function collect(
  text: string,
  pattern: RegExp,
  kind: SensitiveKind,
  spans: SensitiveSpan[],
  group = 0,
): void {
  for (const match of text.matchAll(pattern)) {
    const raw = match[group];
    if (!raw) {
      continue;
    }
    const offset = group === 0 ? 0 : match[0].lastIndexOf(raw);
    if (offset < 0) {
      continue;
    }
    let start = (match.index ?? 0) + offset;
    let end = start + raw.length;
    while (start < end && (text[start] === '"' || text[start] === "'")) {
      start += 1;
    }
    while (end > start && (text[end - 1] === '"' || text[end - 1] === "'")) {
      end -= 1;
    }
    if (end - start < 4) {
      continue;
    }
    const value = text.slice(start, end);
    if (PLACEHOLDER.test(value)) {
      continue;
    }
    spans.push({ start, end, kind });
  }
}

/** sensitiveSpans returns the ranges of the values that have to be hidden.
 * The spans never overlap and are sorted by their position. */
export function sensitiveSpans(text: string): SensitiveSpan[] {
  if (!text) {
    return [];
  }
  const spans: SensitiveSpan[] = [];
  collect(text, PRIVATE_KEY, "privateKey", spans);
  collect(text, URL_PASSWORD, "credentials", spans, 1);
  collect(text, AUTHORIZATION, "credentials", spans, 1);
  for (const pattern of TOKEN_PATTERNS) {
    collect(text, pattern, "token", spans);
  }
  collect(text, SECRET_ASSIGNMENT, "password", spans, 2);
  return merge(spans);
}

/** maskSensitive replaces every sensitive value with dots. */
export function maskSensitive(text: string, placeholder = HIDDEN): string {
  const spans = sensitiveSpans(text);
  if (spans.length === 0) {
    return text;
  }
  let out = "";
  let cursor = 0;
  for (const span of spans) {
    out += text.slice(cursor, span.start) + placeholder;
    cursor = span.end;
  }
  return out + text.slice(cursor);
}

/** merge sorts the spans and joins the overlapping ones. */
function merge(spans: SensitiveSpan[]): SensitiveSpan[] {
  if (spans.length === 0) {
    return spans;
  }
  const sorted = [...spans].sort((a, b) => a.start - b.start || a.end - b.end);
  const merged: SensitiveSpan[] = [sorted[0]];
  for (const span of sorted.slice(1)) {
    const last = merged[merged.length - 1];
    if (span.start < last.end) {
      last.end = Math.max(last.end, span.end);
    } else {
      merged.push({ ...span });
    }
  }
  return merged;
}
