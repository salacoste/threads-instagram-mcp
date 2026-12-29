/**
 * Strict XSS and untrusted-content helpers for Web Studio.
 * All external text is rendered exclusively via escaped Preact text nodes.
 */

/**
 * Allows strictly https:// URLs for external links. Rejects javascript:, data:,
 * http:, file:, and malformed URLs.
 * @param {unknown} raw
 * @returns {string | null}
 */
export function safeHref(raw) {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  try {
    const u = new URL(trimmed);
    if (u.protocol !== "https:") return null;
    if (!u.hostname) return null;
    return u.toString();
  } catch {
    return null;
  }
}

/**
 * Extracts plain text from an untrusted Meta envelope { text, untrusted, source }
 * or a plain string. Always rendered strictly as a Preact text node.
 * @param {unknown} val
 * @returns {{ text: string, untrusted: boolean, source: string }}
 */
export function untrustedText(val) {
  if (val && typeof val === "object" && typeof val.text === "string") {
    return {
      text: val.text,
      untrusted: Boolean(val.untrusted),
      source: typeof val.source === "string" && val.source ? val.source : "meta",
    };
  }
  return {
    text: typeof val === "string" ? val : "",
    untrusted: false,
    source: "",
  };
}

/**
 * Formats an RFC3339 timestamp into a readable local date/time string.
 * @param {string | undefined | null} iso
 * @returns {string}
 */
export function formatDateTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/**
 * Returns the first 12 hex characters of a payload SHA-256 digest.
 * @param {string | undefined | null} digest
 * @returns {string}
 */
export function shortDigest(digest) {
  if (!digest) return "";
  return String(digest).slice(0, 12);
}
