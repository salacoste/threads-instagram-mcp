import { signal } from "../vendor/signals.mjs";

export const sseStatus = signal("disconnected");

const listeners = new Set();
let source = null;
let retryTimer = null;
let retryMs = 1000;

export function onStudioEvent(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

function dispatch(type, rawData) {
  let parsed = rawData;
  if (typeof rawData === "string" && rawData) {
    try {
      parsed = JSON.parse(rawData);
    } catch {
      parsed = rawData;
    }
  }
  for (const fn of listeners) {
    try {
      fn({ type, data: parsed });
    } catch {
      // Isolate listener errors.
    }
  }
}

export function connectSSE() {
  disconnectSSE();
  if (typeof EventSource === "undefined") {
    sseStatus.value = "disconnected";
    return;
  }
  sseStatus.value = "reconnecting";
  const es = new EventSource("/api/v1/events", { withCredentials: true });
  source = es;

  es.onopen = () => {
    sseStatus.value = "connected";
    retryMs = 1000;
  };

  for (const evType of [
    "operation.updated",
    "draft.updated",
    "analytics.updated",
    "crm.flow.updated",
    "crm.lead.updated",
    "crm.lead.deleted",
    "crm.outbox.updated",
    "review.changes_requested",
    "flow.autobound",
    "heartbeat",
  ]) {
    es.addEventListener(evType, (e) => dispatch(evType, e.data));
  }

  es.onmessage = (e) => dispatch("message", e.data);

  es.onerror = () => {
    if (source !== es) return;
    es.close();
    source = null;
    sseStatus.value = "reconnecting";
    const wait = retryMs;
    retryMs = Math.min(retryMs * 2, 15000);
    retryTimer = setTimeout(() => {
      connectSSE();
    }, wait);
  };
}

export function disconnectSSE() {
  if (retryTimer) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
  if (source) {
    source.close();
    source = null;
  }
  sseStatus.value = "disconnected";
}
